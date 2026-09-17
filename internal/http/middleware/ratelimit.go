package middleware

import (
	"context"
	"log/slog"
	"math"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis_rate/v10"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/reqctx"
	"gin-boilerplate/internal/http/response"
)

const (
	resultAllow    = "allow"
	resultDeny     = "deny"
	resultError    = "error"
	resultCanceled = "canceled"
	resultSkipped  = "skipped"
)

type Recorder interface {
	RateLimitDecision(result string)
	RateLimitDegraded(degraded bool)
}

type nopRecorder struct{}

func (nopRecorder) RateLimitDecision(string) {}
func (nopRecorder) RateLimitDegraded(bool)   {}

type Limiter interface {
	Allow(ctx context.Context, key string, limit redis_rate.Limit) (*redis_rate.Result, error)
}

type KeyFunc func(c *gin.Context) string

type RateLimitOptions struct {
	Limiter    Limiter
	Limit      redis_rate.Limit
	PerRoute   map[string]RouteLimit
	Key        KeyFunc
	Recorder   Recorder
	FailClosed bool
}

type RouteLimit struct {
	Rate   int
	Burst  int
	Period time.Duration
}

func SubjectOnly(namespace string) KeyFunc {
	return func(c *gin.Context) string {
		if sub := reqctx.Subject(c.Request.Context()); sub != "" {
			return namespace + ":sub:" + sub
		}
		return ""
	}
}

func RateLimit(o RateLimitOptions) gin.HandlerFunc {
	var degraded atomic.Bool

	rec := o.Recorder
	if rec == nil {
		rec = nopRecorder{}
	}

	return func(c *gin.Context) {
		ctx := c.Request.Context()

		key := o.Key(c)
		if key == "" {
			rec.RateLimitDecision(resultSkipped)
			c.Next()

			return
		}
		limit := o.Limit

		if route := c.FullPath(); route != "" {
			if l, ok := o.PerRoute[c.Request.Method+" "+route]; ok {
				limit = redis_rate.Limit{
					Rate:   l.Rate,
					Burst:  l.Burst,
					Period: l.Period,
				}
				key += ":" + c.Request.Method + " " + route
			}
		}

		res, err := o.Limiter.Allow(ctx, key, limit)
		if err != nil {
			if ctx.Err() != nil {
				rec.RateLimitDecision(resultCanceled)
				c.Next()

				return
			}
			rec.RateLimitDecision(resultError)
			if !degraded.Swap(true) {
				rec.RateLimitDegraded(true)
				mode := "failing open"
				if o.FailClosed {
					mode = "failing closed"
				}
				slog.WarnContext(ctx, "rate limiter unavailable, "+mode,
					slog.String("error", err.Error()))
			}
			if o.FailClosed {
				response.Error(c, apperror.Unavailable("rate limiter unavaibale", err))

				return
			}
			c.Next()

			return
		}
		if degraded.Swap(false) {
			rec.RateLimitDegraded(false)
			slog.InfoContext(ctx, "rate limiter recovered")
		}

		c.Header("RateLimit-Limit", strconv.Itoa(limit.Rate))
		c.Header("RateLimit-Remaining", strconv.Itoa(res.Remaining))
		c.Header("RateLimit-Reset", strconv.Itoa(ceilSeconds(res.ResetAfter)))

		if res.Allowed > 0 {
			rec.RateLimitDecision(resultAllow)
			c.Next()

			return
		}

		rec.RateLimitDecision(resultDeny)
		c.Header("Retry-After", strconv.Itoa(max(1, ceilSeconds(res.RetryAfter))))
		response.Error(c, apperror.RateLimited("too many requests"))
	}
}

func ceilSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(math.Ceil(d.Seconds()))
}

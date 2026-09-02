package router_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-redis/redis_rate/v10"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	. "gin-boilerplate/internal/http/router"
	"gin-boilerplate/internal/metrics"
)

type stubLimiter struct {
	allowed int
	keys    []string
}

func (s *stubLimiter) Allow(
	_ context.Context,
	key string,
	limit redis_rate.Limit,
) (*redis_rate.Result, error) {
	s.keys = append(s.keys, key)

	return &redis_rate.Result{
		Limit:      limit,
		Allowed:    s.allowed,
		Remaining:  0,
		RetryAfter: time.Second,
		ResetAfter: time.Second,
	}, nil
}

func limitOptions(l middleware.Limiter) *middleware.RateLimitOptions {
	return &middleware.RateLimitOptions{
		Limiter: l,
		Limit:   redis_rate.Limit{Rate: 100, Burst: 50, Period: time.Second},
		Key:     middleware.SubjectOnly("gin-boilerplate"),
	}
}

func TestTheLimiterKeysOnTheSubjectWhenAuthRunsFirst(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 1}
	engine := mustEngine(t, Options{
		Config:    config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:       []Registrar{fakeModule{prefix: "/thing"}},
		Auth:      stubVerifier{sub: "user-42"},
		RateLimit: limitOptions(l),
	})

	if rec := call(t, engine, "abc.def.ghi"); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	if len(l.keys) != 1 {
		t.Fatalf("limiter consulted %d times, want 1", len(l.keys))
	}
	if !strings.Contains(l.keys[0], "sub:user-42") {
		t.Errorf("key = %q, want one keyed on the subject: mounted before the auth middleware "+
			"the limiter only ever sees an address, and behind an ingress that is one bucket "+
			"for the whole world", l.keys[0])
	}
}

func TestTheLimiterSkipsTrafficThatCarriesNoSubject(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 1}
	engine := mustEngine(t, Options{
		Config:    config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:       []Registrar{fakeModule{prefix: "/thing"}},
		RateLimit: limitOptions(l),
	})

	if rec := call(t, engine, ""); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	if len(l.keys) != 0 {
		t.Errorf("keys = %v, want none: without a subject there is no identity to bill, and "+
			"per-origin limiting is the ingress's job now", l.keys)
	}
}

func TestARejectedRequestNeverReachesTheRoute(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 0}
	engine := mustEngine(t, Options{
		Config:    config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:       []Registrar{fakeModule{prefix: "/thing"}},
		Auth:      stubVerifier{sub: "user-42"},
		RateLimit: limitOptions(l),
	})

	rec := call(t, engine, "abc.def.ghi")

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	if got := envelopeCode(t, rec); got != "RATE_LIMITED" {
		t.Errorf("code = %q, want %q", got, "RATE_LIMITED")
	}
	if got := rec.Header().Get("Retry-After"); got == "" {
		t.Error("no Retry-After on the 429")
	}
}

func TestALimitedRequestStillReachesTheAccessLog(t *testing.T) {
	logs := useLogs(t)

	l := &stubLimiter{allowed: 0}
	engine := mustEngine(t, Options{
		Config:    config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:       []Registrar{fakeModule{prefix: "/thing"}},
		Auth:      stubVerifier{sub: "user-42"},
		RateLimit: limitOptions(l),
	})

	if rec := call(t, engine, "abc.def.ghi"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}

	attrs := logs.accessAttrs(t)

	if attrs["status"] != "429" {
		t.Errorf("logged status = %q, want %q", attrs["status"], "429")
	}
	if attrs["request_id"] == "" {
		t.Error("the throttled request has no request_id in the access log")
	}
}

func TestALimitedRequestIsStillCountedByMetrics(t *testing.T) {
	silenceLogs(t)

	m := metrics.New()
	l := &stubLimiter{allowed: 0}
	engine := mustEngine(t, Options{
		Config:    config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:       []Registrar{fakeModule{prefix: "/thing"}},
		Auth:      stubVerifier{sub: "user-42"},
		Metrics:   m,
		RateLimit: limitOptions(l),
	})
	admin := NewAdmin([]Registrar{metrics.NewHandler(m)})

	if rec := call(t, engine, "abc.def.ghi"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}

	if body := scrape(t, admin); !strings.Contains(body, `status="429"`) {
		t.Error(`no series with status="429": throttling is invisible on the dashboard, and the ` +
			"first sign of a limit set too low becomes a support ticket")
	}
}

func TestWithoutALimiterEveryRouteBehavesAsBefore(t *testing.T) {
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	if got := statusFor(t, engine, "/api/v1/thing/ping"); got != http.StatusOK {
		t.Errorf("GET /api/v1/thing/ping = %d, want %d: with RATELIMIT_ENABLED unset nothing "+
			"may change", got, http.StatusOK)
	}
}

func TestTheAdminEngineIsNeverLimited(t *testing.T) {
	silenceLogs(t)

	admin := NewAdmin([]Registrar{fakeModule{prefix: "/health"}})

	for range 20 {
		if got := statusFor(t, admin, "/health/ping"); got != http.StatusOK {
			t.Fatalf("GET /health/ping on the admin engine = %d, want %d: a 429 on /health/ready "+
				"reads to Kubernetes as a pod to remove, so load would delete the pods that were "+
				"coping with it", got, http.StatusOK)
		}
	}
}

func TestTheLimiterIsMountedAfterTheAuthMiddleware(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 1}
	engine := mustEngine(t, Options{
		Config:    config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:       []Registrar{fakeModule{prefix: "/thing"}},
		Auth:      stubVerifier{sub: "user-42"},
		RateLimit: limitOptions(l),
	})

	if rec := call(t, engine, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	if len(l.keys) != 0 {
		t.Errorf("the limiter was consulted %d times for a request with no token: an "+
			"unauthenticated flood would spend a Redis round trip each", len(l.keys))
	}
}

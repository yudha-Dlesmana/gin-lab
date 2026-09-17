package middleware_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis_rate/v10"

	"gin-boilerplate/internal/apperror"
	. "gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"
)

type fakeLimiter struct {
	result *redis_rate.Result
	err    error
	keys   []string
	calls  int
}

func (f *fakeLimiter) Allow(
	_ context.Context,
	key string,
	_ redis_rate.Limit,
) (*redis_rate.Result, error) {
	f.calls++
	f.keys = append(f.keys, key)

	return f.result, f.err
}

const remainingAfterOne = 49

func allowed(resetAfter time.Duration) *redis_rate.Result {
	return &redis_rate.Result{
		Allowed:    1,
		Remaining:  remainingAfterOne,
		ResetAfter: resetAfter,
		RetryAfter: -1,
	}
}

func denied(retryAfter, resetAfter time.Duration) *redis_rate.Result {
	return &redis_rate.Result{
		Allowed:    0,
		Remaining:  0,
		RetryAfter: retryAfter,
		ResetAfter: resetAfter,
	}
}

func limitedEngine(t *testing.T, l Limiter, key KeyFunc) (*gin.Engine, *handlerProbe) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	if key == nil {
		key = func(*gin.Context) string { return "fixed" }
	}

	probe := &handlerProbe{}
	engine := gin.New()
	engine.Use(RateLimit(RateLimitOptions{
		Limiter: l,
		Limit:   redis_rate.Limit{Rate: 100, Burst: 50, Period: time.Second},
		Key:     key,
	}))
	engine.GET("/api/v1/things", func(c *gin.Context) {
		probe.reached = true
		c.Status(http.StatusOK)
	})

	return engine, probe
}

func getThings(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/things", nil))

	return rec
}

func TestRateLimitLetsAnAllowedRequestThrough(t *testing.T) {
	l := &fakeLimiter{result: allowed(700 * time.Millisecond)}
	engine, probe := limitedEngine(t, l, nil)

	rec := getThings(t, engine)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !probe.reached {
		t.Error("the handler never ran")
	}
}

func TestRateLimitAdvertisesTheBudgetOnAnAllowedRequest(t *testing.T) {
	l := &fakeLimiter{result: allowed(700 * time.Millisecond)}
	engine, _ := limitedEngine(t, l, nil)

	rec := getThings(t, engine)

	for header, want := range map[string]string{
		"RateLimit-Limit":     "100",
		"RateLimit-Remaining": "49",
		"RateLimit-Reset":     "1",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q: a client cannot pace itself without the budget, and "+
				"the only alternative is to discover the limit by hitting it", header, got, want)
		}
	}
}

func TestRateLimitRejectsWithTheStandardEnvelope(t *testing.T) {
	l := &fakeLimiter{result: denied(400*time.Millisecond, time.Second)}
	engine, probe := limitedEngine(t, l, nil)

	rec := getThings(t, engine)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	if probe.reached {
		t.Error("the handler ran on a rejected request: the limit protects what is behind it, " +
			"so the work must not happen")
	}
	if got := errorBodyOf(t, rec)["code"]; got != string(apperror.CodeRateLimited) {
		t.Errorf("code = %v, want %q", got, apperror.CodeRateLimited)
	}
}

func TestRateLimitNeverAsksTheClientToRetryImmediately(t *testing.T) {
	cases := map[string]time.Duration{
		"sub second": 400 * time.Millisecond,
		"exactly 1s": time.Second,
		"over 1s":    1200 * time.Millisecond,
		"zero":       0,
		"negative":   -1,
	}

	for name, retryAfter := range cases {
		t.Run(name, func(t *testing.T) {
			l := &fakeLimiter{result: denied(retryAfter, time.Second)}
			engine, _ := limitedEngine(t, l, nil)

			got := getThings(t, engine).Header().Get("Retry-After")

			if got == "0" || got == "" || got == "-1" {
				t.Errorf("Retry-After = %q for a %v wait: the client retries at once, is refused "+
					"again, and the limiter turns into a busy loop", got, retryAfter)
			}
		})
	}
}

func TestRateLimitRoundsTheRetryUpNotDown(t *testing.T) {
	l := &fakeLimiter{result: denied(1200*time.Millisecond, 2*time.Second)}
	engine, _ := limitedEngine(t, l, nil)

	if got := getThings(t, engine).Header().Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q, want %q: rounding 1.2s down to 1 sends the client back "+
			"before the budget exists", got, "2")
	}
}

func TestRateLimitFailsOpenWhenTheLimiterIsUnreachable(t *testing.T) {
	useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, probe := limitedEngine(t, l, nil)

	rec := getThings(t, engine)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: a limiter outage must not become a service outage",
			rec.Code, http.StatusOK)
	}
	if !probe.reached {
		t.Error("the handler never ran while the limiter was down")
	}
}

func TestRateLimitAdvertisesNoBudgetItCannotKnow(t *testing.T) {
	useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, _ := limitedEngine(t, l, nil)

	rec := getThings(t, engine)

	for _, header := range []string{"RateLimit-Limit", "RateLimit-Remaining", "RateLimit-Reset"} {
		if got := rec.Header().Get(header); got != "" {
			t.Errorf("%s = %q while the limiter was down: an invented budget is worse than none, "+
				"because the client paces itself by it", header, got)
		}
	}
}

func messagesOf(logs *capture, level slog.Level) []string {
	var out []string
	for i := range logs.records {
		if logs.records[i].Level == level {
			out = append(out, logs.records[i].Message)
		}
	}

	return out
}

func TestRateLimitLogsOncePerOutageNotOncePerRequest(t *testing.T) {
	logs := useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, _ := limitedEngine(t, l, nil)

	for range 5 {
		getThings(t, engine)
	}

	warnings := messagesOf(logs, slog.LevelWarn)
	if len(warnings) != 1 {
		t.Fatalf("%d warnings for 5 failed requests: %v\nat any real rate this buries every "+
			"other line in the log, exactly when the log is being read",
			len(warnings), warnings)
	}
	// The message names the mode, and the two modes produce opposite traffic from the same
	// outage. Nobody greps for a word that is not there, so the text is asserted, not just
	// the count.
	if warnings[0] != "rate limiter unavailable, failing open" {
		t.Errorf("warning = %q, want %q", warnings[0], "rate limiter unavailable, failing open")
	}
}

func TestRateLimitLogsAgainAfterRecovery(t *testing.T) {
	logs := useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, _ := limitedEngine(t, l, nil)

	getThings(t, engine)
	getThings(t, engine)

	l.err = nil
	l.result = allowed(time.Second)
	getThings(t, engine)

	l.err = errors.New("dial tcp: connection refused")
	getThings(t, engine)

	if warnings := messagesOf(logs, slog.LevelWarn); len(warnings) != 2 {
		t.Errorf("warnings = %d, want 2: the second outage is a new event and must be visible",
			len(warnings))
	}
	if infos := messagesOf(logs, slog.LevelInfo); len(infos) != 1 {
		t.Errorf("recovery lines = %d, want 1", len(infos))
	}
}

func TestSubjectOnlyPrefersTheSubject(t *testing.T) {
	gin.SetMode(gin.TestMode)

	key := SubjectOnly("billing")

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
	c.Request = c.Request.WithContext(reqctx.WithSubject(c.Request.Context(), "user-42"))

	if got, want := key(c), "billing:sub:user-42"; got != want {
		t.Errorf("key = %q, want %q", got, want)
	}
}

func TestSubjectOnlyYieldsNoKeyWithoutASubject(t *testing.T) {
	gin.SetMode(gin.TestMode)

	key := SubjectOnly("billing")

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
	c.Request.RemoteAddr = "203.0.113.7:51234"

	if got := key(c); got != "" {
		t.Errorf("key = %q, want empty: keying an anonymous request on anything at all hands "+
			"every caller behind one address a single shared bucket, and per-origin limiting "+
			"belongs to the ingress now", got)
	}
}

func TestAnonymousRequestNeverReachesTheLimiter(t *testing.T) {
	l := &fakeLimiter{result: allowed(time.Second)}

	engine, probe := limitedEngine(t, l, SubjectOnly("billing"))

	rec := getThings(t, engine)

	if l.calls != 0 {
		t.Errorf("limiter calls = %d, want 0: an empty key would name one bucket that every "+
			"anonymous caller shares", l.calls)
	}
	if !probe.reached {
		t.Error("handler not reached: a skipped decision still has to serve the request")
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("RateLimit-Limit"); got != "" {
		t.Errorf("RateLimit-Limit = %q, want empty: no verdict was reached, so there is no "+
			"quota to report", got)
	}
}

func TestSubjectOnlyNamespacesByService(t *testing.T) {
	gin.SetMode(gin.TestMode)

	billing, _ := gin.CreateTestContext(httptest.NewRecorder())
	billing.Request = httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
	billing.Request = billing.Request.WithContext(
		reqctx.WithSubject(billing.Request.Context(), "user-42"),
	)

	if SubjectOnly("billing")(billing) == SubjectOnly("shipping")(billing) {
		t.Error("two services produce the same key for one subject: they share a Redis, so one " +
			"service's traffic would spend the other's budget")
	}
}

func TestTwoSubjectsDoNotShareABudget(t *testing.T) {
	l := &fakeLimiter{result: allowed(time.Second)}

	engine, _ := limitedEngine(t, l, SubjectOnly("billing"))
	engine.Use()

	for _, sub := range []string{"user-1", "user-2"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
		req = req.WithContext(reqctx.WithSubject(req.Context(), sub))
		engine.ServeHTTP(httptest.NewRecorder(), req)
	}

	if len(l.keys) != 2 || l.keys[0] == l.keys[1] {
		t.Errorf("keys = %v, want two different ones: one bucket for every caller is not a rate "+
			"limit, it is a queue", l.keys)
	}
}

func TestCeilSeconds(t *testing.T) {
	cases := map[time.Duration]int{
		-time.Second:             0,
		0:                        0,
		time.Millisecond:         1,
		400 * time.Millisecond:   1,
		time.Second:              1,
		1200 * time.Millisecond:  2,
		59 * time.Second:         59,
		59500 * time.Millisecond: 60,
	}

	for d, want := range cases {
		if got := CeilSeconds(d); got != want {
			t.Errorf("ceilSeconds(%v) = %d, want %d", d, got, want)
		}
	}
}

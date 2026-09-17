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
)

func closedEngine(t *testing.T, l Limiter, rec Recorder) (*gin.Engine, *handlerProbe) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	probe := &handlerProbe{}
	engine := gin.New()
	engine.Use(RateLimit(RateLimitOptions{
		Limiter:    l,
		Limit:      redis_rate.Limit{Rate: 100, Burst: 50, Period: time.Second},
		Key:        func(*gin.Context) string { return "fixed" },
		Recorder:   rec,
		FailClosed: true,
	}))
	engine.GET("/api/v1/things", func(c *gin.Context) {
		probe.reached = true
		c.Status(http.StatusOK)
	})

	return engine, probe
}

func TestFailClosedRejectsWhenTheLimiterIsUnreachable(t *testing.T) {
	useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, probe := closedEngine(t, l, nil)

	rec := getThings(t, engine)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d: FailClosed is set but the request was served anyway, "+
			"so the option is wired through config and read by nothing",
			rec.Code, http.StatusServiceUnavailable)
	}
	if probe.reached {
		t.Error("the handler ran with no quota applied: under FailClosed one subject can still " +
			"issue unbounded requests, which is the exact condition the mode exists to prevent")
	}
	if got := errorBodyOf(t, rec)["code"]; got != string(apperror.CodeUnavailable) {
		t.Errorf("code = %v, want %q: RATE_LIMITED would tell the client it spent its quota "+
			"and invite a retry against a limiter that is just as dead",
			got, apperror.CodeUnavailable)
	}
}

func TestFailClosedSendsNoBudgetHeaders(t *testing.T) {
	useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, _ := closedEngine(t, l, nil)

	rec := getThings(t, engine)

	for _, header := range []string{
		"RateLimit-Limit", "RateLimit-Remaining", "RateLimit-Reset", "Retry-After",
	} {
		if got := rec.Header().Get(header); got != "" {
			t.Errorf("%s = %q on a fail-closed rejection: the limiter never answered, so every "+
				"one of these numbers would be invented", header, got)
		}
	}
}

// The gauge and the decision counter are the only signals an operator has during the outage.
// Fail-closed must raise them exactly as fail-open does, or switching the mode switches off
// the alerting with it.
func TestFailClosedStillReportsTheOutage(t *testing.T) {
	useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	rec := &fakeRecorder{}
	engine, _ := closedEngine(t, l, rec)

	getThings(t, engine)

	if len(rec.decisions) != 1 || rec.decisions[0] != "error" {
		t.Errorf("decisions = %v, want [error]: a rejection recorded as deny would read as a "+
			"quota breach on the dashboard instead of an outage", rec.decisions)
	}
	if len(rec.degraded) != 1 || !rec.degraded[0] {
		t.Errorf("degraded = %v, want [true]: the gauge is what tells an operator the limiter "+
			"stopped counting, whichever way the mode sends the request", rec.degraded)
	}
}

func TestFailClosedWarnsOncePerOutage(t *testing.T) {
	logs := useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, _ := closedEngine(t, l, nil)

	for range 5 {
		getThings(t, engine)
	}

	warnings := messagesOf(logs, slog.LevelWarn)
	if len(warnings) != 1 {
		t.Fatalf("%d warnings for 5 failed requests: %v\nthe transition guard must hold in "+
			"both modes", len(warnings), warnings)
	}
	if warnings[0] != "rate limiter unavailable, failing closed" {
		t.Errorf("warning = %q: the line must name the mode, because the same outage produces "+
			"opposite traffic depending on it", warnings[0])
	}
}

// response.Error logs every 5xx, and that log point is per request, not per transition. This
// test does not object to that — it pins the cost so the volume is a known property of the
// mode rather than a surprise during the first outage.
func TestFailClosedLogsAnErrorPerRejectedRequest(t *testing.T) {
	logs := useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, _ := closedEngine(t, l, nil)

	const requests = 5
	for range requests {
		getThings(t, engine)
	}

	if got := len(messagesOf(logs, slog.LevelError)); got != requests {
		t.Errorf("error lines = %d for %d rejected requests, want %d: response.Error writes one "+
			"per 5xx, so this number is the log volume a Redis outage costs under FailClosed",
			got, requests, requests)
	}
}

// A client that hung up is not a request the limiter blocked. It never reaches the FailClosed
// branch, and counting it as one would make the outage look larger than it is.
func TestFailClosedPassesThroughAfterTheClientLeft(t *testing.T) {
	useCapture(t)

	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	rec := &fakeRecorder{}
	engine, probe := closedEngine(t, l, rec)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/things", nil).WithContext(ctx))

	if !probe.reached {
		t.Error("a canceled request was rejected as a fail-closed denial: nobody is waiting " +
			"for that 503, and the decision counter now reads as blocked traffic")
	}
	if len(rec.decisions) != 1 || rec.decisions[0] != "canceled" {
		t.Errorf("decisions = %v, want [canceled]", rec.decisions)
	}
	if len(rec.degraded) != 0 {
		t.Errorf("degraded = %v, want no write: one disconnected client must not raise the "+
			"outage gauge", rec.degraded)
	}
}

func TestFailClosedChangesNothingWhileTheLimiterAnswers(t *testing.T) {
	useCapture(t)

	l := &fakeLimiter{result: allowed(time.Second)}
	engine, probe := closedEngine(t, l, nil)

	rec := getThings(t, engine)

	if rec.Code != http.StatusOK || !probe.reached {
		t.Fatalf("status = %d, handler reached = %v: FailClosed must only touch the error "+
			"branch, not the decision the limiter actually made", rec.Code, probe.reached)
	}
	if got := rec.Header().Get("RateLimit-Remaining"); got == "" {
		t.Error("no budget headers on a healthy allow: the mode leaked into the normal path")
	}
}

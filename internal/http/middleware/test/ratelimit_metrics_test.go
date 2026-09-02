package middleware_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis_rate/v10"

	. "gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/metrics"
)

type fakeRecorder struct {
	decisions []string
	degraded  []bool
}

func (f *fakeRecorder) RateLimitDecision(result string) {
	f.decisions = append(f.decisions, result)
}

func (f *fakeRecorder) RateLimitDegraded(degraded bool) {
	f.degraded = append(f.degraded, degraded)
}

func recordedEngine(t *testing.T, l Limiter, rec Recorder) (*gin.Engine, *handlerProbe) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	probe := &handlerProbe{}
	engine := gin.New()
	engine.Use(RateLimit(RateLimitOptions{
		Limiter:  l,
		Limit:    redis_rate.Limit{Rate: 100, Burst: 50, Period: time.Second},
		Key:      func(*gin.Context) string { return "fixed" },
		Recorder: rec,
	}))
	engine.GET("/api/v1/things", func(c *gin.Context) {
		probe.reached = true
		c.Status(http.StatusOK)
	})

	return engine, probe
}

func getThingsAfterTheClientLeft(t *testing.T, h http.Handler) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	h.ServeHTTP(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/api/v1/things", nil).WithContext(ctx),
	)
}

func TestEveryDecisionIsRecorded(t *testing.T) {
	cases := map[string]struct {
		result *redis_rate.Result
		want   string
	}{
		"allowed": {result: allowed(time.Second), want: ResultAllow},
		"denied":  {result: denied(time.Second, time.Second), want: ResultDeny},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := &fakeRecorder{}
			engine, _ := recordedEngine(t, &fakeLimiter{result: tc.result}, rec)

			getThings(t, engine)

			if len(rec.decisions) != 1 || rec.decisions[0] != tc.want {
				t.Errorf("decisions = %v, want [%s]: an unrecorded outcome is invisible to "+
					"every query built on this counter", rec.decisions, tc.want)
			}
		})
	}
}

func TestAnOutageIsRecordedAsAnErrorAndRaisesTheGauge(t *testing.T) {
	useCapture(t)

	rec := &fakeRecorder{}
	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, probe := recordedEngine(t, l, rec)

	getThings(t, engine)

	if len(rec.decisions) != 1 || rec.decisions[0] != ResultError {
		t.Errorf("decisions = %v, want [%s]", rec.decisions, ResultError)
	}
	if len(rec.degraded) != 1 || !rec.degraded[0] {
		t.Errorf("degraded = %v, want [true]: fail-open with no gauge is a silent hole, which "+
			"is the whole reason the gauge exists", rec.degraded)
	}
	if !probe.reached {
		t.Error("the handler never ran: recording must not change the fail-open behaviour")
	}
}

func TestTheGaugeRisesOncePerOutageNotOncePerRequest(t *testing.T) {
	useCapture(t)

	rec := &fakeRecorder{}
	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, _ := recordedEngine(t, l, rec)

	for range 5 {
		getThings(t, engine)
	}

	if len(rec.degraded) != 1 {
		t.Errorf("gauge writes = %v for 5 failed requests, want one: Set on every request is "+
			"work the scrape cannot see anyway", rec.degraded)
	}
	if len(rec.decisions) != 5 {
		t.Errorf("decisions = %v, want 5: the counter is the per-request signal, the gauge is "+
			"the state, and collapsing the counter loses the rate", rec.decisions)
	}
}

func TestTheGaugeFallsOnRecovery(t *testing.T) {
	useCapture(t)

	rec := &fakeRecorder{}
	l := &fakeLimiter{err: errors.New("dial tcp: connection refused")}
	engine, _ := recordedEngine(t, l, rec)

	getThings(t, engine)

	l.err = nil
	l.result = allowed(time.Second)
	getThings(t, engine)

	want := []bool{true, false}
	if len(rec.degraded) != len(want) || rec.degraded[1] {
		t.Errorf("degraded = %v, want %v: a gauge that never comes down keeps the alert firing "+
			"long after Redis is back", rec.degraded, want)
	}
}

func TestARequestThatDiedOnItsOwnIsNotAnOutage(t *testing.T) {
	logs := useCapture(t)

	rec := &fakeRecorder{}
	l := &fakeLimiter{err: context.Canceled}
	engine, probe := recordedEngine(t, l, rec)

	getThingsAfterTheClientLeft(t, engine)

	if len(rec.decisions) != 1 || rec.decisions[0] != ResultCanceled {
		t.Errorf("decisions = %v, want [%s]: a client hanging up is not Redis being down",
			rec.decisions, ResultCanceled)
	}
	if len(rec.degraded) != 0 {
		t.Errorf("degraded = %v, want no write at all: one disconnected client would page "+
			"whoever is on call", rec.degraded)
	}
	if warnings := messagesOf(logs, slog.LevelWarn); len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}
	if !probe.reached {
		t.Error("the handler never ran")
	}
}

func TestClientCancelsDoNotFlapTheGaugeAgainstHealthyTraffic(t *testing.T) {
	logs := useCapture(t)

	rec := &fakeRecorder{}
	l := &fakeLimiter{err: context.Canceled}
	engine, _ := recordedEngine(t, l, rec)

	for range 3 {
		getThingsAfterTheClientLeft(t, engine)

		l.err = nil
		l.result = allowed(time.Second)
		getThings(t, engine)

		l.err = context.Canceled
	}

	if len(rec.degraded) != 0 {
		t.Errorf("gauge writes = %v, want none: alternating cancel and success toggles the "+
			"state on every pair, and the alert becomes noise nobody reads", rec.degraded)
	}
	if n := len(messagesOf(logs, slog.LevelWarn)) + len(messagesOf(logs, slog.LevelInfo)); n != 0 {
		t.Errorf("log lines = %d, want 0: the same flap writes two lines per request pair", n)
	}
}

func TestARecorderIsOptional(t *testing.T) {
	engine, probe := recordedEngine(t, &fakeLimiter{result: allowed(time.Second)}, nil)

	if code := getThings(t, engine).Code; code != http.StatusOK {
		t.Fatalf("status = %d, want %d", code, http.StatusOK)
	}
	if !probe.reached {
		t.Error("the handler never ran without a recorder")
	}
}

func scrape(t *testing.T, m *metrics.Metrics) string {
	t.Helper()

	h := metrics.NewHandler(m)
	engine := gin.New()
	h.RegisterRoutes(engine.Group("/").Group(h.Prefix()))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want %d", rec.Code, http.StatusOK)
	}

	return rec.Body.String()
}

func TestEveryResultTheMiddlewareEmitsIsAKnownSeries(t *testing.T) {
	useCapture(t)

	m := metrics.New()
	l := &fakeLimiter{result: allowed(time.Second)}
	engine, _ := recordedEngine(t, l, m)

	getThings(t, engine)

	l.result = denied(time.Second, time.Second)
	getThings(t, engine)

	l.err = errors.New("dial tcp: connection refused")
	getThings(t, engine)

	l.err = context.Canceled
	getThingsAfterTheClientLeft(t, engine)

	getThings(t, keylessEngine(t, l, m))

	body := scrape(t, m)
	for _, want := range []string{
		`ratelimit_decisions_total{result="allow"} 1`,
		`ratelimit_decisions_total{result="deny"} 1`,
		`ratelimit_decisions_total{result="error"} 1`,
		`ratelimit_decisions_total{result="canceled"} 1`,
		`ratelimit_decisions_total{result="skipped"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("scrape is missing %s", want)
		}
	}
	if got := strings.Count(body, "ratelimit_decisions_total{"); got != 5 {
		t.Errorf("series = %d, want 5: the middleware emitted a label the metrics package does "+
			"not pre-create, so that series stays absent until it first fires and every alert "+
			"built on it reads as no data", got)
	}
}

func keylessEngine(t *testing.T, l Limiter, rec Recorder) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	engine.Use(RateLimit(RateLimitOptions{
		Limiter:  l,
		Limit:    redis_rate.Limit{Rate: 100, Burst: 50, Period: time.Second},
		Key:      func(*gin.Context) string { return "" },
		Recorder: rec,
	}))
	engine.GET("/api/v1/things", func(c *gin.Context) { c.Status(http.StatusOK) })

	return engine
}

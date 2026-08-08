package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	dto "github.com/prometheus/client_model/go"
)

// series returns every http_request_duration_seconds series keyed by its
// labels, rendered as "method=GET,path=/ping,status=200". Gather sorts label
// pairs by name, so the key is deterministic
func series(t *testing.T, m *Metrics) map[string]*dto.Histogram {
	t.Helper()

	families, err := m.registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}

	out := make(map[string]*dto.Histogram)
	for _, f := range families {
		if f.GetName() != "http_request_duration_seconds" {
			continue
		}
		for _, metric := range f.GetMetric() {
			pairs := make([]string, 0, len(metric.GetLabel()))
			for _, l := range metric.GetLabel() {
				pairs = append(pairs, l.GetName()+"="+l.GetValue())
			}
			out[strings.Join(pairs, ",")] = metric.GetHistogram()
		}
	}

	return out
}

func inFlight(t *testing.T, m *Metrics) float64 {
	t.Helper()

	families, err := m.registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, f := range families {
		if f.GetName() == "http_requests_in_flight" {
			return f.GetMetric()[0].GetGauge().GetValue()
		}
	}
	t.Fatal("http_requests_in_flight is not registered")

	return 0
}

// recorded builds the public chain the router assembles: the recorder sits
// outside recovery, which is what lets it observe the status recovery wrote
func recorded(m *Metrics) *gin.Engine {
	engine := gin.New()
	engine.Use(m.Middleware(), gin.RecoveryWithWriter(io.Discard))

	return engine
}

func get(engine *gin.Engine, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(method, path, nil))

	return rec
}

func TestRecordsMethodRouteAndStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	engine := recorded(m)
	engine.GET("/things/:id", func(c *gin.Context) { c.Status(http.StatusCreated) })

	get(engine, http.MethodGet, "/things/42")
	get(engine, http.MethodGet, "/things/43")

	got := series(t, m)
	if len(got) != 1 {
		t.Fatalf("len(series) = %d, want 1: two IDs on one route must share a series, or "+
			"the label is the URL and every ID buys a new one", len(got))
	}

	h, ok := got["method=GET,path=/things/:id,status=201"]
	if !ok {
		t.Fatalf("series keys = %v, want the route pattern, not the concrete path", keysOf(got))
	}
	if h.GetSampleCount() != 2 {
		t.Errorf("sample count = %d, want 2", h.GetSampleCount())
	}
}

// The 504 a timed-out request answers is written outside the engine, after this
// middleware's defer has already read Writer.Status() — which is 200 when the
// handler wrote nothing at all. Recorded that way, every timeout is a success
// as far as an error-rate alert is concerned.
//
// The silent way to get the fix wrong is to read the deadline off the
// *gin.Context rather than the request's. It compiles, because gin.Context
// satisfies context.Context, and it is always false: Err() returns nil unless
// engine.ContextWithFallback is set, and nothing sets it. The label goes back
// to 200 and no test that only reads the log would notice.
func TestATimedOutRequestIsRecordedAsGatewayTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	engine := recorded(m)
	engine.GET("/slow", func(c *gin.Context) { <-c.Request.Context().Done() })

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/slow", nil).WithContext(ctx))

	got := series(t, m)
	if _, ok := got["method=GET,path=/slow,status=504"]; !ok {
		t.Errorf("series keys = %v, want status=504: the timeout was recorded as whatever "+
			"status the handler happened to leave behind", keysOf(got))
	}
}

// The histogram's _count is the request counter: nothing else records one, so
// a series that never reaches the histogram is a request that was never
// counted at all
func TestNoSeparateRequestCounterExists(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	families, err := m.registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, f := range families {
		if f.GetName() == "http_requests_total" {
			t.Error("http_requests_total is back: it duplicates " +
				"http_request_duration_seconds_count, and the two drift the first time " +
				"an error path misses one of them")
		}
	}
}

// A histogram named _seconds whose samples are nanoseconds lands every request
// in the +Inf bucket, so every quantile reads 10s forever and no dashboard
// says why
func TestLatencyIsRecordedInSeconds(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	engine := recorded(m)
	engine.GET("/slow", func(c *gin.Context) {
		time.Sleep(10 * time.Millisecond)
		c.Status(http.StatusOK)
	})

	get(engine, http.MethodGet, "/slow")

	h, ok := series(t, m)["method=GET,path=/slow,status=200"]
	if !ok {
		t.Fatal("no series for GET /slow")
	}
	if sum := h.GetSampleSum(); sum < 0.005 || sum >= 1 {
		t.Errorf("sample sum = %v, want a 10ms request to land near 0.01: "+
			"milliseconds would read ~10, nanoseconds ~1e7", sum)
	}
}

// FullPath is empty for anything routing did not match. Falling back to
// URL.Path there hands any caller a fresh series per GET /aaa1, /aaa2, ...
// until the scrape itself is the outage
func TestUnmatchedRequestsCollapseIntoOneSeries(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	engine := recorded(m)
	// off by default, and without it gin answers a wrong method with 404 —
	// the 405 path would silently never be exercised
	engine.HandleMethodNotAllowed = true
	engine.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, p := range []string{"/aaa1", "/aaa2", "/aaa3"} {
		if code := get(engine, http.MethodGet, p).Code; code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want %d", p, code, http.StatusNotFound)
		}
	}
	if code := get(engine, http.MethodPost, "/ping").Code; code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /ping = %d, want %d", code, http.StatusMethodNotAllowed)
	}

	got := series(t, m)
	if len(got) != 2 {
		t.Fatalf("len(series) = %d, want 2 (one per status): %v", len(got), keysOf(got))
	}

	notFound, ok := got["method=GET,path=unmatched,status=404"]
	if !ok {
		t.Fatalf("404s did not collapse into %q: %v", unmatched, keysOf(got))
	}
	if notFound.GetSampleCount() != 3 {
		t.Errorf("404 sample count = %d, want 3 in one series", notFound.GetSampleCount())
	}
	if _, ok := got["method=POST,path=unmatched,status=405"]; !ok {
		t.Errorf("405 did not collapse into %q: %v", unmatched, keysOf(got))
	}
}

// Recording after Next instead of in a defer drops exactly the requests worth
// measuring the moment the middleware moves inside recovery, which the tracing
// item reorders it to do
func TestRecordsTheStatusRecoveryProduced(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	engine := recorded(m)
	engine.GET("/boom", func(c *gin.Context) { panic("kaboom") })

	if code := get(engine, http.MethodGet, "/boom").Code; code != http.StatusInternalServerError {
		t.Fatalf("GET /boom = %d, want %d", code, http.StatusInternalServerError)
	}

	got := series(t, m)
	if _, ok := got["method=GET,path=/boom,status=500"]; !ok {
		t.Errorf("panic recorded as %v, want status=500", keysOf(got))
	}
}

func TestInFlightRisesDuringTheRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	engine := recorded(m)

	var during float64
	engine.GET("/ping", func(c *gin.Context) {
		during = inFlight(t, m)
		c.Status(http.StatusOK)
	})

	get(engine, http.MethodGet, "/ping")

	if during != 1 {
		t.Errorf("in flight during the request = %v, want 1: Inc has to run before Next", during)
	}
	if after := inFlight(t, m); after != 0 {
		t.Errorf("in flight after the request = %v, want 0", after)
	}
}

// A gauge that climbs and never falls is worse than no gauge: it reads as a
// pile-up that no restart-free evidence can contradict
func TestInFlightReturnsToZeroAfterPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	engine := recorded(m)
	engine.GET("/boom", func(c *gin.Context) { panic("kaboom") })

	get(engine, http.MethodGet, "/boom")

	if got := inFlight(t, m); got != 0 {
		t.Errorf("in flight = %v, want 0: Dec has to unwind through a defer", got)
	}
}

// The test above cannot fail while recovery sits downstream: it swallows the
// panic, so Next returns normally and even a Dec written after Next runs. The
// difference only shows with nothing left to recover, which is what the
// recorder faces the moment the tracing item reorders it inside Recovery. Both
// the gauge and the observation have to survive a panic passing straight
// through
func TestPanicPassingThroughStillUnwindsTheRecorder(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	engine := gin.New()
	engine.Use(m.Middleware())
	engine.GET("/boom", func(c *gin.Context) { panic("kaboom") })

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic did not reach the caller, so this proves nothing")
			}
		}()
		get(engine, http.MethodGet, "/boom")
	}()

	if got := inFlight(t, m); got != 0 {
		t.Errorf("in flight = %v, want 0: Dec has to unwind through a defer", got)
	}
	if got := series(t, m); len(got) == 0 {
		t.Error("the panicking request was never observed: recording after Next " +
			"drops exactly the requests worth measuring")
	}
}

// Registering "/" under the group would make the route /metrics/, leaving bare
// /metrics to a 301 that holds only as long as every scraper follows redirects
func TestExposeAnswersTheBareMetricsPath(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	h := NewHandler(m)

	// the same two-step mount router.mount performs on the admin engine
	engine := gin.New()
	h.RegisterRoutes(engine.Group("/").Group(h.Prefix()))

	rec := get(engine, http.MethodGet, "/metrics")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want %d (a 3xx means the route is /metrics/)",
			rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "http_requests_in_flight") {
		t.Error("scrape does not carry our own collectors")
	}
}

// The Go collector comes free with the default registry and has to be added by
// hand to ours; promhttp_metric_handler_errors_total only exists because
// HandlerOpts carries Registry, and without it a failing collector is silent.
// process_* is deliberately unchecked: it is Linux-only and empty on darwin
func TestScrapeCarriesRuntimeAndHandlerErrorMetrics(t *testing.T) {
	gin.SetMode(gin.TestMode)

	m := New()
	h := NewHandler(m)

	engine := gin.New()
	h.RegisterRoutes(engine.Group("/").Group(h.Prefix()))

	body := get(engine, http.MethodGet, "/metrics").Body.String()
	for _, want := range []string{"go_goroutines", "promhttp_metric_handler_errors_total"} {
		if !strings.Contains(body, want) {
			t.Errorf("scrape is missing %s", want)
		}
	}
}

// The default registry is package-level state: on it, a second New panics with
// a duplicate registration and no test can get back to a clean slate
func TestNewCanBeCalledTwice(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("second New panicked, so the registry is shared: %v", r)
		}
	}()

	first, second := New(), New()
	if first.registry == second.registry {
		t.Error("both instances share one registry")
	}
}

func keysOf(m map[string]*dto.Histogram) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

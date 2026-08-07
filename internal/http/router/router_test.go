package router

import (
	"context"
	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/logging"
	"gin-boilerplate/internal/metrics"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type fakeModule struct {
	prefix string
}

func (f fakeModule) Prefix() string { return f.prefix }
func (f fakeModule) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/ping", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })
}

type panickingModule struct{}

func (panickingModule) Prefix() string { return "/boom" }
func (panickingModule) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/ping", func(*gin.Context) { panic("boom") })
}

func silenceLogs(t *testing.T) {
	t.Helper()

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

// Takes an http.Handler rather than a *gin.Engine: New returns the engine
// already wrapped, and both shapes have to be reachable from the same helper.
func statusFor(t *testing.T, h http.Handler, path string) int {
	t.Helper()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

	return rec.Code
}

func TestModulesMountUnderTheAPIBasePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := newEngine(Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	for path, want := range map[string]int{
		"/api/v1/thing/ping": http.StatusOK,
		"/thing/ping":        http.StatusNotFound,
	} {
		if got := statusFor(t, engine, path); got != want {
			t.Errorf("GET %s = %d, want %d", path, got, want)
		}
	}
}

// slowModule keeps working after its deadline fires, which is what a handler
// that ignores its context looks like from the outside — and the only shape
// that can tell a bounded request apart from one that merely reports a timeout
// once the work happens to finish.
type slowModule struct {
	hold time.Duration
}

func (slowModule) Prefix() string { return "/slow" }
func (s slowModule) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/ping", func(c *gin.Context) {
		<-c.Request.Context().Done()
		time.Sleep(s.hold)
		c.Status(http.StatusOK)
	})
}

// The only thing that proves New returns the engine already wrapped. gin cannot
// cancel a handler, so without the wrapper this request runs to completion and
// answers 200.
//
// The status alone is not the assertion. A wrapper that answered 504 only once
// the handler finally returned would satisfy it while leaving the client
// waiting exactly as long as before — measured, that is what gin-contrib's
// timeout does without an explicit Flush. So the deadline is asserted as a
// duration, and the handler holds well past it on purpose.
func TestNewBoundsTheRequestAtTheHandlerTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	const (
		timeout = 200 * time.Millisecond
		hold    = 600 * time.Millisecond
	)

	srv := httptest.NewServer(New(Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{slowModule{hold: hold}},
	}, timeout))
	t.Cleanup(srv.Close)

	// The client carries a deadline of its own, and it is not belt and braces.
	// Remove the wrapper and the request context never gets a deadline at all,
	// so the handler waits on a Done that only the client closing can reach:
	// without this the failure is a hung test that ends at the package timeout
	// instead of a message naming the cause.
	client := &http.Client{Timeout: timeout + hold}

	start := time.Now()
	res, err := client.Get(srv.URL + "/api/v1/slow/ping")
	if err != nil {
		t.Fatalf("no response within %v: the handler was never bounded, so New is "+
			"returning the engine unwrapped (%v)", client.Timeout, err)
	}
	elapsed := time.Since(start)
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()

	if res.StatusCode != http.StatusGatewayTimeout {
		t.Errorf("status = %d, want %d", res.StatusCode, http.StatusGatewayTimeout)
	}
	if elapsed > timeout+hold/2 {
		t.Errorf("client waited %v for a %v deadline: the response is delivered when the "+
			"handler finishes, not when the deadline fires", elapsed.Round(time.Millisecond), timeout)
	}
	if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q, want application/json: net/http sniffed the body", got)
	}
	if res.Header.Get(middleware.HeaderRequestID) == "" {
		t.Error("no X-Request-Id on the timeout response: the header was set inside the engine, " +
			"where it never reaches the wire")
	}
	if !strings.Contains(string(body), string(apperror.CodeDeadlineExceeded)) {
		t.Errorf("body = %s, want the error envelope carrying %s",
			body, apperror.CodeDeadlineExceeded)
	}
}

func TestDuplicatePrefixPanics(t *testing.T) {
	gin.SetMode(gin.TestMode)

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("newEngine did not panic on duplicate prefix")
		}
		msg, ok := r.(string)
		if !ok || !strings.Contains(msg, "/dup") {
			t.Errorf("panic does not name the offending prefix: %v", r)
		}
	}()

	newEngine(Options{
		Config: config.AppConfig{Env: "production"},
		API: []Registrar{
			fakeModule{prefix: "/dup"},
			fakeModule{prefix: "/dup"},
		},
	})
}

func TestSwaggerOnlyInDevelopment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	prod := newEngine(Options{Config: config.AppConfig{Env: "production"}})
	if got := statusFor(t, prod, "/swagger/index.html"); got != http.StatusNotFound {
		t.Errorf("swagger reachable in production: status %d, want %d", got, http.StatusNotFound)
	}
	dev := newEngine(Options{Config: config.AppConfig{Env: "development"}})
	if got := statusFor(t, dev, "/swagger/index.html"); got == http.StatusNotFound {
		t.Error("swagger is not served in development")
	}
	if got := statusFor(t, dev, "/"); got != http.StatusTemporaryRedirect {
		t.Errorf("dev root = %d, want %d", got, http.StatusTemporaryRedirect)
	}
}

// Operational routes live on the admin listener so the ingress cannot reach
// them: readiness reports dependency errors verbatim, and pprof will land here
// next. Mounting the same registrar on both engines would undo all of that
// while every probe kept answering 200, so nothing would look broken.
func TestAdminModulesStayOffThePublicEngine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	mods := []Registrar{fakeModule{prefix: "/health"}}

	admin := NewAdmin(mods)
	if got := statusFor(t, admin, "/health/ping"); got != http.StatusOK {
		t.Errorf("admin engine: GET /health/ping = %d, want %d", got, http.StatusOK)
	}

	public := newEngine(Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})
	if got := statusFor(t, public, "/health/ping"); got != http.StatusNotFound {
		t.Errorf("public engine: GET /health/ping = %d, want %d", got, http.StatusNotFound)
	}
	if got := statusFor(t, public, "/api/v1/health/ping"); got != http.StatusNotFound {
		t.Errorf("public engine: GET /api/v1/health/ping = %d, want %d", got, http.StatusNotFound)
	}
}

// The admin engine deliberately runs without Logger and RequestID, and it
// would be easy to drop Recovery along with them. A panic in a readiness
// checker must still come back as a response, or the kubelet reads a dropped
// connection as a dead pod and restarts a process that was only ever serving a
// broken dependency.
func TestAdminEngineRecoversPanics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	admin := NewAdmin([]Registrar{panickingModule{}})

	if got := statusFor(t, admin, "/boom/ping"); got != http.StatusInternalServerError {
		t.Errorf("GET /boom/ping = %d, want %d", got, http.StatusInternalServerError)
	}
}

func scrape(t *testing.T, admin *gin.Engine) string {
	t.Helper()

	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want %d", rec.Code, http.StatusOK)
	}

	return rec.Body.String()
}

// The registry is one object shared by two engines: the recorder on the public
// one, the exposition on the admin one. A field that is carried but never used
// would leave every test above green and every dashboard empty
func TestPublicTrafficReachesTheRegistry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	m := metrics.New()
	public := newEngine(Options{
		Config:  config.AppConfig{Env: "production"},
		API:     []Registrar{fakeModule{prefix: "/thing"}},
		Metrics: m,
	})
	admin := NewAdmin([]Registrar{metrics.NewHandler(m)})

	if got := statusFor(t, public, "/api/v1/thing/ping"); got != http.StatusOK {
		t.Fatalf("GET /api/v1/thing/ping = %d, want %d", got, http.StatusOK)
	}

	if body := scrape(t, admin); !strings.Contains(body, `path="/api/v1/thing/ping"`) {
		t.Error("public traffic never reached the registry: Options.Metrics is carried but unused")
	}
}

// What is measured is business traffic. Counting the scrape and the probes
// would put the admin engine's own latency in the same histogram as the API's,
// and Prometheus scraping itself is a series that only ever describes
// Prometheus
func TestAdminTrafficIsNeverRecorded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	m := metrics.New()
	admin := NewAdmin([]Registrar{
		metrics.NewHandler(m),
		fakeModule{prefix: "/health"},
	})

	if got := statusFor(t, admin, "/health/ping"); got != http.StatusOK {
		t.Fatalf("GET /health/ping = %d, want %d", got, http.StatusOK)
	}
	scrape(t, admin)

	// the second scrape is the one that could show the first
	body := scrape(t, admin)
	for _, unwanted := range []string{`path="/metrics"`, `path="/health/ping"`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("admin traffic was recorded as %s", unwanted)
		}
	}
}

// NewAdmin takes no options at all, so mounting the recorder there is a
// compile error rather than something review has to catch — the same reason
// Options.System was deleted instead of left empty. All a test can add is that
// the public engine gained exactly one middleware and the admin engine none
func TestTheRecorderReachesOnlyThePublicEngine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	plain := newEngine(Options{Config: config.AppConfig{Env: "production"}})
	instrumented := newEngine(Options{
		Config:  config.AppConfig{Env: "production"},
		Metrics: metrics.New(),
	})

	if len(instrumented.Handlers) != len(plain.Handlers)+1 {
		t.Errorf("public middleware = %d with metrics, %d without, want exactly one more",
			len(instrumented.Handlers), len(plain.Handlers))
	}
	if got := len(NewAdmin(nil).Handlers); got != 1 {
		t.Errorf("admin middleware = %d, want 1 (Recovery alone)", got)
	}
}

// Every other test in this file builds a router without metrics. Nil has to
// stay a working router, or the package cannot be constructed in isolation
func TestNilMetricsLeavesTheRouterUsable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := newEngine(Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	if got := statusFor(t, engine, "/api/v1/thing/ping"); got != http.StatusOK {
		t.Errorf("GET /api/v1/thing/ping = %d, want %d", got, http.StatusOK)
	}
}

// captureLogs records slog output instead of formatting it, so a test can read
// the access log's attributes back
type captureLogs struct {
	slog.Handler
	records []slog.Record
}

func (c *captureLogs) Enabled(context.Context, slog.Level) bool { return true }

func (c *captureLogs) Handle(_ context.Context, r slog.Record) error {
	c.records = append(c.records, r)

	return nil
}

func (c *captureLogs) accessAttrs(t *testing.T) map[string]string {
	t.Helper()

	out := make(map[string]string)
	for i := range c.records {
		if c.records[i].Message != "request" {
			continue
		}
		c.records[i].Attrs(func(a slog.Attr) bool {
			out[a.Key] = a.Value.String()
			return true
		})
	}
	if len(out) == 0 {
		t.Fatal("no access log record")
	}

	return out
}

// traced installs a real SDK TracerProvider whose spans land in a recorder, and
// the W3C propagator otelgin reads. Both are globals — otelgin takes no
// provider from router.New, it reads otel.GetTracerProvider()
func traced(t *testing.T) (*tracetest.SpanRecorder, *captureLogs) {
	t.Helper()

	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})

	// logging.New is what puts the ids on the record now, so it belongs in the
	// chain here exactly as main installs it. What these tests still own is the
	// part it cannot supply: that RequestID and otelgin ran *before* Logger, so
	// there was something in the context for it to find
	logs := &captureLogs{Handler: slog.NewTextHandler(io.Discard, nil)}
	prev := slog.Default()
	slog.SetDefault(slog.New(logging.New(logs)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return rec, logs
}

func tracedEngine(mods ...Registrar) *gin.Engine {
	return newEngine(Options{
		Config:  config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:     mods,
		Tracing: true,
	})
}

// The whole point of the middleware reorder. otelgin restores the pre-span
// request context in its own defer, so a Logger placed upstream of it reads a
// context with no span and logs no trace id at all — the span and the log line
// stay two records nothing can join
func TestTracedRequestJoinsTheAccessLogToItsSpan(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, logs := traced(t)

	engine := tracedEngine(fakeModule{prefix: "/thing"})
	if got := statusFor(t, engine, "/api/v1/thing/ping"); got != http.StatusOK {
		t.Fatalf("GET /api/v1/thing/ping = %d, want %d", got, http.StatusOK)
	}

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("len(spans) = %d, want 1: otelgin is not on the public engine", len(spans))
	}

	attrs := logs.accessAttrs(t)
	if got := attrs["trace_id"]; got != spans[0].SpanContext().TraceID().String() {
		t.Errorf("log trace_id = %q, span trace id = %q: the two cannot be joined",
			got, spans[0].SpanContext().TraceID())
	}
	if attrs["request_id"] == "" {
		t.Error("request_id is empty, so RequestID no longer runs before Logger")
	}
}

// An inbound traceparent has to survive all the way to the log line, or this
// service shows up in the caller's trace while its own logs cannot be found
// from it
func TestInboundTraceparentReachesTheAccessLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, logs := traced(t)

	const traceID = "0af7651916cd43dd8448eb211c80319c"
	engine := tracedEngine(fakeModule{prefix: "/thing"})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/thing/ping", nil)
	req.Header.Set("traceparent", "00-"+traceID+"-b7ad6b7169203331-01")
	engine.ServeHTTP(httptest.NewRecorder(), req)

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("len(spans) = %d, want 1", len(spans))
	}
	if got := spans[0].SpanContext().TraceID().String(); got != traceID {
		t.Errorf("span trace id = %q, want %q: the inbound trace was not continued", got, traceID)
	}
	if got := logs.accessAttrs(t)["trace_id"]; got != traceID {
		t.Errorf("log trace_id = %q, want %q", got, traceID)
	}
}

// Span names carry the same cardinality risk the metrics labels did. otelgin
// already uses FullPath and falls back to the bare method when nothing matched,
// which is its version of the unmatched constant — worth locking, since a
// SpanNameFormatter option exists and someone will reach for it
func TestSpanNameIsTheRoutePatternNeverTheURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, _ := traced(t)

	engine := tracedEngine(fakeModule{prefix: "/thing"})
	statusFor(t, engine, "/api/v1/thing/ping")
	statusFor(t, engine, "/aaa1")
	statusFor(t, engine, "/aaa2")

	var names []string
	for _, s := range rec.Ended() {
		names = append(names, s.Name())
	}
	if len(names) != 3 {
		t.Fatalf("span names = %v, want 3", names)
	}
	if names[0] != "GET /api/v1/thing/ping" {
		t.Errorf("matched span name = %q, want the route pattern", names[0])
	}
	if names[1] != "GET" || names[2] != "GET" {
		t.Errorf("unmatched span names = %v, want both to be the bare method: "+
			"one span name per unknown URL is the same cardinality bomb as the metrics labels",
			names[1:])
	}
}

// Recovery is innermost, so the 500 it writes is what otelgin reads on the way
// out. A span that stays Unset for a request the client saw fail is a trace
// that hides the failure
func TestRecoveredPanicMarksTheSpanAsError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, _ := traced(t)

	engine := tracedEngine(panickingModule{})
	if got := statusFor(t, engine, "/api/v1/boom/ping"); got != http.StatusInternalServerError {
		t.Fatalf("GET /api/v1/boom/ping = %d, want %d", got, http.StatusInternalServerError)
	}

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("len(spans) = %d, want 1", len(spans))
	}
	if got := spans[0].Status().Code; got != codes.Error {
		t.Errorf("span status = %v, want %v", got, codes.Error)
	}
}

// Same argument as the metrics recorder: what is traced is business traffic.
// NewAdmin takes no options, so this is a compile-time guarantee — the test
// only records that probes and scrapes produce no spans
func TestAdminEngineIsNotTraced(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, _ := traced(t)

	admin := NewAdmin([]Registrar{fakeModule{prefix: "/health"}})
	if got := statusFor(t, admin, "/health/ping"); got != http.StatusOK {
		t.Fatalf("GET /health/ping = %d, want %d", got, http.StatusOK)
	}

	if spans := rec.Ended(); len(spans) != 0 {
		t.Errorf("admin traffic produced %d spans, want 0", len(spans))
	}
}

// Tracing off must leave no span and no half-filled fields behind
func TestTracingDisabledProducesNoSpanAndNoTraceID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, logs := traced(t)

	engine := newEngine(Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})
	statusFor(t, engine, "/api/v1/thing/ping")

	if spans := rec.Ended(); len(spans) != 0 {
		t.Errorf("Tracing=false produced %d spans, want 0", len(spans))
	}
	if got, ok := logs.accessAttrs(t)["trace_id"]; ok {
		t.Errorf("trace_id = %q with tracing off, want the field to be absent", got)
	}
}

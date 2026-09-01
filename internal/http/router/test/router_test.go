package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/bind"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/response"
	. "gin-boilerplate/internal/http/router"
	"gin-boilerplate/internal/logging"
	"gin-boilerplate/internal/metrics"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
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
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

func mustHandler(t *testing.T, opts Options, handlerTimeout time.Duration, maxBodyBytes int64) http.Handler {
	t.Helper()

	h, err := New(opts, handlerTimeout, maxBodyBytes)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	return h
}

func mustEngine(t *testing.T, opts Options) *gin.Engine {
	t.Helper()

	engine, err := NewEngine(opts)
	if err != nil {
		t.Fatalf("newEngine: %v", err)
	}

	return engine
}

func statusFor(t *testing.T, h http.Handler, path string) int {
	t.Helper()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

	return rec.Code
}

func TestModulesMountUnderTheAPIBasePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := mustEngine(t, Options{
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

type bindingModule struct{}

func (bindingModule) Prefix() string { return "/thing" }
func (bindingModule) RegisterRoutes(g *gin.RouterGroup) {
	g.POST("/json", func(c *gin.Context) {
		var payload struct {
			Name string `json:"name" binding:"required"`
		}
		if err := c.ShouldBindJSON(&payload); err != nil {
			response.Error(c, bind.Error(err))

			return
		}
		c.Status(http.StatusOK)
	})
	g.POST("/upload", func(c *gin.Context) {
		if _, err := c.FormFile("file"); err != nil {
			response.Error(c, bind.Error(err))

			return
		}
		c.Status(http.StatusOK)
	})
}

const testBodyLimit = 256

type envelope struct {
	Error struct {
		Code    apperror.Code `json:"code"`
		Message string        `json:"message"`
	} `json:"error"`
}

type apiWire struct {
	status int
	closed bool
	body   envelope
}

func postThrough(t *testing.T, path, contentType string, body io.Reader) apiWire {
	t.Helper()

	srv := httptest.NewServer(mustHandler(t, Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{bindingModule{}},
	}, time.Minute, testBodyLimit))
	t.Cleanup(srv.Close)

	req, err := http.NewRequest(http.MethodPost, srv.URL+path, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", contentType)

	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("no response: %v", err)
	}
	defer func() { _ = res.Body.Close() }()

	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}

	var got envelope
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("response is not the error envelope (%v): %s", err, raw)
		}
	}

	return apiWire{status: res.StatusCode, closed: res.Close, body: got}
}

func TestOversizeJSONIsRejectedAsTooLargeNotAsMalformed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	payload, err := json.Marshal(map[string]string{
		"name": strings.Repeat("a", testBodyLimit),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	got := postThrough(t, "/api/v1/thing/json", "application/json", bytes.NewReader(payload))

	if got.status != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want %d", got.status, http.StatusRequestEntityTooLarge)
	}
	if got.body.Error.Code != apperror.CodePayloadTooLarge {
		t.Errorf("code = %q, want %q: the JSON was well formed and only too long, so telling "+
			"the caller it is malformed sends them looking for a bug they do not have",
			got.body.Error.Code, apperror.CodePayloadTooLarge)
	}
	if !got.closed {
		t.Error("the 413 did not close the connection: MaxBody is no longer the outermost " +
			"wrapper in New, so MaxBytesReader received a wrapped ResponseWriter and the " +
			"server never learned to stop reading")
	}
}

func TestBodyUnderTheLimitStillBinds(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	got := postThrough(t, "/api/v1/thing/json", "application/json",
		strings.NewReader(`{"name":"ok"}`))

	if got.status != http.StatusOK {
		t.Errorf("status = %d (%s), want %d: the limit rejects ordinary requests",
			got.status, got.body.Error.Code, http.StatusOK)
	}
}

func TestMalformedJSONUnderTheLimitStaysAValidationError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	got := postThrough(t, "/api/v1/thing/json", "application/json",
		strings.NewReader(`{"name":`))

	if got.status != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d", got.status, http.StatusUnprocessableEntity)
	}
	if got.body.Error.Code != apperror.CodeValidation {
		t.Errorf("code = %q, want %q: the MaxBytesError branch swallowed every binding error",
			got.body.Error.Code, apperror.CodeValidation)
	}
}

func multipartBody(t *testing.T, size int) (string, io.Reader) {
	t.Helper()

	buf := &bytes.Buffer{}
	w := multipart.NewWriter(buf)

	part, err := w.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(bytes.Repeat([]byte("a"), size)); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	return w.FormDataContentType(), buf
}

func TestOversizeUploadIsRejectedAsTooLarge(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	contentType, body := multipartBody(t, testBodyLimit)
	got := postThrough(t, "/api/v1/thing/upload", contentType, body)

	if got.status != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want %d: ParseMultipartForm buried the MaxBytesError instead of "+
			"passing it through, so bind.Error needs a second branch for this path",
			got.status, http.StatusRequestEntityTooLarge)
	}
	if got.body.Error.Code != apperror.CodePayloadTooLarge {
		t.Errorf("code = %q, want %q", got.body.Error.Code, apperror.CodePayloadTooLarge)
	}
}

func TestMultipartMemoryIsCappedBelowGinsDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const ginDefault = 32 << 20

	got := mustEngine(t, Options{Config: config.AppConfig{Env: "production"}}).MaxMultipartMemory
	if got != MaxMultipartMemory {
		t.Errorf("MaxMultipartMemory = %d, want %d: dropping the assignment restores gin's %d "+
			"default, so every concurrent upload holds that much in RAM before spilling to disk",
			got, int64(MaxMultipartMemory), ginDefault)
	}
}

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

func TestNewBoundsTheRequestAtTheHandlerTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	const (
		timeout  = 200 * time.Millisecond
		hold     = 600 * time.Millisecond
		maxbytes = 8388608
	)

	srv := httptest.NewServer(mustHandler(t, Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{slowModule{hold: hold}},
	}, timeout, maxbytes))
	t.Cleanup(srv.Close)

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

	mustEngine(t, Options{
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

	prod := mustEngine(t, Options{Config: config.AppConfig{Env: "production"}})
	if got := statusFor(t, prod, "/swagger/index.html"); got != http.StatusNotFound {
		t.Errorf("swagger reachable in production: status %d, want %d", got, http.StatusNotFound)
	}
	dev := mustEngine(t, Options{Config: config.AppConfig{Env: "development"}})
	if got := statusFor(t, dev, "/swagger/index.html"); got == http.StatusNotFound {
		t.Error("swagger is not served in development")
	}
	if got := statusFor(t, dev, "/"); got != http.StatusTemporaryRedirect {
		t.Errorf("dev root = %d, want %d", got, http.StatusTemporaryRedirect)
	}
}

func TestAdminModulesStayOffThePublicEngine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	mods := []Registrar{fakeModule{prefix: "/health"}}

	admin := NewAdmin(mods)
	if got := statusFor(t, admin, "/health/ping"); got != http.StatusOK {
		t.Errorf("admin engine: GET /health/ping = %d, want %d", got, http.StatusOK)
	}

	public := mustEngine(t, Options{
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

func TestPublicTrafficReachesTheRegistry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	m := metrics.New()
	public := mustEngine(t, Options{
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

	body := scrape(t, admin)
	for _, unwanted := range []string{`path="/metrics"`, `path="/health/ping"`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("admin traffic was recorded as %s", unwanted)
		}
	}
}

func TestTheRecorderReachesOnlyThePublicEngine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	plain := mustEngine(t, Options{Config: config.AppConfig{Env: "production"}})
	instrumented := mustEngine(t, Options{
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

func TestNilMetricsLeavesTheRouterUsable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	if got := statusFor(t, engine, "/api/v1/thing/ping"); got != http.StatusOK {
		t.Errorf("GET /api/v1/thing/ping = %d, want %d", got, http.StatusOK)
	}
}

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

func traced(t *testing.T) (*tracetest.SpanRecorder, *captureLogs) {
	t.Helper()

	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})

	logs := &captureLogs{Handler: slog.DiscardHandler}
	prev := slog.Default()
	slog.SetDefault(slog.New(logging.NewContextHandler(logs)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return rec, logs
}

func tracedEngine(t *testing.T, mods ...Registrar) *gin.Engine {
	t.Helper()

	return mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    mods,
	})
}

func TestTracedRequestJoinsTheAccessLogToItsSpan(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, logs := traced(t)

	engine := tracedEngine(t, fakeModule{prefix: "/thing"})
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

func TestInboundTraceparentReachesTheAccessLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, logs := traced(t)

	const traceID = "0af7651916cd43dd8448eb211c80319c"
	engine := tracedEngine(t, fakeModule{prefix: "/thing"})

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

func TestSpanNameIsTheRoutePatternNeverTheURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, _ := traced(t)

	engine := tracedEngine(t, fakeModule{prefix: "/thing"})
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

func TestRecoveredPanicMarksTheSpanAsError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, _ := traced(t)

	engine := tracedEngine(t, panickingModule{})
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

func TestTracingDisabledProducesNoSpanAndNoTraceID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec, logs := traced(t)

	otel.SetTracerProvider(noop.NewTracerProvider())

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})
	statusFor(t, engine, "/api/v1/thing/ping")

	if spans := rec.Ended(); len(spans) != 0 {
		t.Errorf("a noop TracerProvider produced %d spans, want 0", len(spans))
	}
	if got, ok := logs.accessAttrs(t)["trace_id"]; ok {
		t.Errorf("trace_id = %q with no TracerProvider installed, "+
			"want the field to be absect", got)
	}
}

type lateFailingModule struct {
	cause error
}

func (lateFailingModule) Prefix() string { return "/late" }
func (m lateFailingModule) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/ping", func(c *gin.Context) {
		<-c.Request.Context().Done()
		response.Error(c, apperror.Unavailable("upstream service is unavailable", m.cause))
	})
}

type recorder struct {
	slog.Handler
	mu      sync.Mutex
	records []slog.Record
	want    int
	full    chan struct{}
}

func recordLogs(t *testing.T, want int) *recorder {
	t.Helper()

	r := &recorder{Handler: slog.DiscardHandler, want: want, full: make(chan struct{})}
	prev := slog.Default()
	slog.SetDefault(slog.New(logging.NewContextHandler(r)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return r
}

func (r *recorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *recorder) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.records = append(r.records, rec)
	if len(r.records) == r.want {
		close(r.full)
	}

	return nil
}

func (r *recorder) await(t *testing.T, d time.Duration) []slog.Record {
	t.Helper()

	select {
	case <-r.full:
	case <-time.After(d):
		r.mu.Lock()
		got := len(r.records)
		r.mu.Unlock()
		t.Fatalf("records = %d after %v, want %d", got, d, r.want)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]slog.Record(nil), r.records...)
}

func fieldsOf(r slog.Record) map[string]string {
	out := make(map[string]string)
	r.Attrs(func(a slog.Attr) bool {
		out[a.Key] = a.Value.String()

		return true
	})

	return out
}

func TestALateRequestIsLoggedTwiceFromTwoAngles(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		timeout  = 200 * time.Millisecond
		maxbytes = 8388608
	)
	cause := errors.New("GET http://downstream/orders: 503: downstream exploded")

	logs := recordLogs(t, 2)

	srv := httptest.NewServer(mustHandler(t, Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{lateFailingModule{cause: cause}},
	}, timeout, maxbytes))
	t.Cleanup(srv.Close)

	res, err := (&http.Client{Timeout: 5 * time.Second}).Get(srv.URL + "/api/v1/late/ping")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()

	if res.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want %d", res.StatusCode, http.StatusGatewayTimeout)
	}
	if strings.Contains(string(body), cause.Error()) {
		t.Errorf("body = %s, want the generic timeout envelope", body)
	}

	records := logs.await(t, 2*time.Second)

	if records[0].Message != "request failed" || records[1].Message != "request" {
		t.Fatalf("messages = %q then %q, want %q then %q: Logger writes from a defer, so the "+
			"handler's own verdict is always recorded first",
			records[0].Message, records[1].Message, "request failed", "request")
	}

	failed, access := records[0], records[1]

	if failed.Level != slog.LevelError {
		t.Errorf("%q level = %v, want %v", failed.Message, failed.Level, slog.LevelError)
	}
	if got := fieldsOf(failed)["error"]; !strings.Contains(got, cause.Error()) {
		t.Errorf("error = %q, want it to carry %q: this line is the only place the cause survives, "+
			"because the response was already written", got, cause)
	}

	if access.Level != slog.LevelWarn {
		t.Errorf("%q level = %v, want %v", access.Message, access.Level, slog.LevelWarn)
	}
	if got := fieldsOf(access)["status"]; got != "504" {
		t.Errorf("status = %q, want %q: the handler answered 503 and the writer was already spent, "+
			"so only reqctx.TimedOut can tell the access log what the client actually got", got, "504")
	}

	first, second := fieldsOf(failed)["request_id"], fieldsOf(access)["request_id"]
	if first == "" {
		t.Fatal("no request_id on either line: ContextHandler is what makes these two joinable, " +
			"and without it they are two unrelated lines in a shared log")
	}
	if first != second {
		t.Errorf("request_id = %q and %q: the two angles no longer describe one request", first, second)
	}
	if got := res.Header.Get(middleware.HeaderRequestID); got != first {
		t.Errorf("X-Request-Id = %q, log = %q: the caller cannot find their own request", got, first)
	}
}

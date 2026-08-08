package tracing

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gin-boilerplate/internal/config"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

const flushBudget = 2 * time.Second

// collector stands in for Tempo. The exporter posts uncompressed protobuf to
// /v1/traces, so the payload can be decoded here and asserted on directly —
// the only way to prove the endpoint, the resource and the sampler without
// running a real collector.
//
// It decodes as TracesData rather than the collector package's
// ExportTraceServiceRequest. Both carry resource_spans as field 1, so the same
// bytes satisfy either, and this is the narrower type for reading a payload.
// It buys nothing in dependency weight: otlptracehttp already links the
// collector package, and gRPC with it
func collector(t *testing.T) (*httptest.Server, <-chan *tracepb.TracesData) {
	t.Helper()

	exported := make(chan *tracepb.TracesData, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read export body: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		var req tracepb.TracesData
		if err := proto.Unmarshal(body, &req); err != nil {
			t.Errorf("unmarshal export body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		exported <- &req
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	return srv, exported
}

// capture keeps the records instead of formatting them, so a test can assert on
// level and attributes rather than on a rendered line
type capture struct {
	slog.Handler
	mu      sync.Mutex
	records []slog.Record
}

func (c *capture) Enabled(context.Context, slog.Level) bool { return true }

func (c *capture) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r)

	return nil
}

func silenceLogs(t *testing.T) {
	t.Helper()

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

func appConfig() config.AppConfig {
	return config.AppConfig{Name: "gin-boilerplate", Version: "v9.9.9-test", Env: "production"}
}

func spanNames(req *tracepb.TracesData) []string {
	var out []string
	for _, rs := range req.GetResourceSpans() {
		for _, ss := range rs.GetScopeSpans() {
			for _, s := range ss.GetSpans() {
				out = append(out, s.GetName())
			}
		}
	}

	return out
}

func resourceAttrs(req *tracepb.TracesData) map[string]string {
	out := make(map[string]string)
	for _, rs := range req.GetResourceSpans() {
		for _, a := range rs.GetResource().GetAttributes() {
			out[a.GetKey()] = a.GetValue().GetStringValue()
		}
	}

	return out
}

// emit starts and ends one span through the global provider, which is the only
// handle the rest of the codebase ever gets — instrumentation libraries read
// otel.GetTracerProvider(), never a value Setup returned
func emit(name string) {
	_, span := otel.Tracer("test").Start(context.Background(), name)
	span.End()
}

// Disabled tracing must hand back something callable, or every caller grows a
// nil check. Comparing funcs is not possible, so this leans on a real
// TracerProvider returning context.Canceled on a dead context while the noop
// returns nil — which also keeps the test independent of whatever an earlier
// test left in the global provider
func TestDisabledTracingReturnsACallableNoop(t *testing.T) {
	shutdown, err := Setup(context.Background(), config.TracingConfig{Enabled: false}, appConfig())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if shutdown == nil {
		t.Fatal("Setup returned a nil Shutdown, so every caller has to nil-check it")
	}

	dead, cancel := context.WithCancel(context.Background())
	cancel()

	if err := shutdown(dead); err != nil {
		t.Errorf("noop shutdown on a cancelled context = %v, want nil", err)
	}
}

// Proves three decisions at once: the configured endpoint is the one used, the
// span reaches it, and service.name/service.version come from cfg.App rather
// than from OTEL_* env vars the SDK would read on its own
func TestSpansReachTheConfiguredEndpointCarryingServiceIdentity(t *testing.T) {
	silenceLogs(t)
	srv, exported := collector(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Enabled:     true,
		Endpoint:    srv.URL,
		SampleRatio: 1,
	}, appConfig())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	emit("GET /api/v1/thing/ping")

	ctx, cancel := context.WithTimeout(context.Background(), flushBudget)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	select {
	case req := <-exported:
		if got := spanNames(req); len(got) != 1 || got[0] != "GET /api/v1/thing/ping" {
			t.Errorf("span names = %v, want one named GET /api/v1/thing/ping", got)
		}

		attrs := resourceAttrs(req)
		if attrs["service.name"] != "gin-boilerplate" {
			t.Errorf("service.name = %q, want %q", attrs["service.name"], "gin-boilerplate")
		}
		if attrs["service.version"] != "v9.9.9-test" {
			t.Errorf("service.version = %q, want %q", attrs["service.version"], "v9.9.9-test")
		}
	case <-time.After(flushBudget):
		t.Fatal("nothing reached the collector: the configured endpoint was not the one used")
	}
}

// The batcher holds spans for five seconds by default, so without the closer
// registered in a.closers a pod that stops cleanly still loses whatever the
// batch was holding. This is the whole reason that registration exists
func TestShutdownIsWhatFlushesTheBatch(t *testing.T) {
	silenceLogs(t)
	srv, exported := collector(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Enabled:     true,
		Endpoint:    srv.URL,
		SampleRatio: 1,
	}, appConfig())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	emit("GET /ping")

	select {
	case <-exported:
		t.Fatal("the span left before shutdown, so this test proves nothing about flushing")
	case <-time.After(300 * time.Millisecond):
	}

	ctx, cancel := context.WithTimeout(context.Background(), flushBudget)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	select {
	case <-exported:
	case <-time.After(flushBudget):
		t.Error("shutdown did not flush the batch")
	}
}

// A flush against a context that is already done gives up immediately and drops
// everything it held. app.New must therefore build a fresh context for the
// closer: the one handed to New is main's startup context, deadline 10s, long
// dead by the time shutdown runs
func TestFlushOnADeadContextLosesTheBatch(t *testing.T) {
	silenceLogs(t)
	srv, exported := collector(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Enabled:     true,
		Endpoint:    srv.URL,
		SampleRatio: 1,
	}, appConfig())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	emit("GET /ping")

	dead, cancel := context.WithCancel(context.Background())
	cancel()

	if err := shutdown(dead); err == nil {
		t.Error("shutdown on a dead context returned nil, so the app could not tell the flush failed")
	}
	select {
	case <-exported:
		t.Error("the batch survived a dead context, which contradicts the reason app.New builds its own")
	case <-time.After(300 * time.Millisecond):
	}
}

// The two halves of ParentBased(TraceIDRatioBased(r)) have to be tested at a
// ratio that can tell them apart. At ratio 0 the ratio alone drops everything;
// ParentBased is the part that still honours a caller who already sampled. Drop
// ParentBased and this is the test that goes red — a service that silently
// stops appearing in traces that started elsewhere
func TestParentBasedKeepsAnInboundSampledTraceAtRatioZero(t *testing.T) {
	silenceLogs(t)
	srv, exported := collector(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Enabled:     true,
		Endpoint:    srv.URL,
		SampleRatio: 0,
	}, appConfig())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	ctx := otel.GetTextMapPropagator().Extract(context.Background(), propagation.MapCarrier{
		"traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
	})
	_, span := otel.Tracer("test").Start(ctx, "GET /ping")
	if !span.IsRecording() {
		t.Error("an inbound sampled trace was dropped at ratio 0, so ParentBased is missing")
	}
	span.End()

	flushCtx, cancel := context.WithTimeout(context.Background(), flushBudget)
	defer cancel()
	if err := shutdown(flushCtx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	select {
	case req := <-exported:
		if got := spanNames(req); len(got) != 1 {
			t.Errorf("span names = %v, want exactly one", got)
		}
	case <-time.After(flushBudget):
		t.Error("the inbound sampled trace never reached the collector")
	}
}

// ParentBased wraps the ratio so an inbound sampled request stays sampled. At
// ratio 0 a root span is dropped, which is what makes the knob mean anything
func TestSampleRatioZeroDropsRootSpans(t *testing.T) {
	silenceLogs(t)
	srv, exported := collector(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Enabled:     true,
		Endpoint:    srv.URL,
		SampleRatio: 0,
	}, appConfig())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	_, span := otel.Tracer("test").Start(context.Background(), "GET /ping")
	if span.IsRecording() {
		t.Error("a root span records at ratio 0, so the sampler is not wired to SampleRatio")
	}
	span.End()

	ctx, cancel := context.WithTimeout(context.Background(), flushBudget)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	select {
	case req := <-exported:
		t.Errorf("a dropped span was exported anyway: %v", spanNames(req))
	case <-time.After(300 * time.Millisecond):
	}
}

// Without the propagator the SDK ignores traceparent entirely: every request
// starts a fresh trace here and the caller's trace ends at this service
func TestPropagatorContinuesAnIncomingTrace(t *testing.T) {
	silenceLogs(t)
	srv, _ := collector(t)

	if _, err := Setup(context.Background(), config.TracingConfig{
		Enabled:     true,
		Endpoint:    srv.URL,
		SampleRatio: 1,
	}, appConfig()); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	const (
		traceID = "0af7651916cd43dd8448eb211c80319c"
		spanID  = "b7ad6b7169203331"
	)
	carrier := propagation.MapCarrier{
		"traceparent": "00-" + traceID + "-" + spanID + "-01",
	}

	ctx := otel.GetTextMapPropagator().Extract(context.Background(), carrier)
	_, span := otel.Tracer("test").Start(ctx, "GET /ping")
	defer span.End()

	sc := span.SpanContext()
	if got := sc.TraceID().String(); got != traceID {
		t.Errorf("trace id = %s, want %s: the incoming trace was not continued", got, traceID)
	}
	if !sc.IsSampled() {
		t.Error("an inbound sampled trace was not kept sampled, so ParentBased is missing")
	}

	// and the same propagator has to put it back on the way out, or the next
	// hop starts over instead
	out := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, out)
	if out.Get("traceparent") == "" {
		t.Error("the propagator injects no traceparent, so outbound calls break the chain")
	}
}

// The SDK reports its own failures through the standard log package, which
// would put bare text between the JSON lines in production — the same problem
// http.Server.ErrorLog had. Warn, not Error: a collector being down costs
// traces and nothing else, and must not page anyone
func TestSDKErrorsGoThroughSlog(t *testing.T) {
	logs := &capture{Handler: slog.NewTextHandler(io.Discard, nil)}
	prev := slog.Default()
	slog.SetDefault(slog.New(logs))
	t.Cleanup(func() { slog.SetDefault(prev) })

	srv, _ := collector(t)
	if _, err := Setup(context.Background(), config.TracingConfig{
		Enabled:     true,
		Endpoint:    srv.URL,
		SampleRatio: 1,
	}, appConfig()); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	otel.Handle(errors.New("export blew up"))

	if len(logs.records) == 0 {
		t.Fatal("an SDK error reached no slog handler, so it went to stderr as bare text")
	}
	rec := logs.records[len(logs.records)-1]
	if rec.Level != slog.LevelWarn {
		t.Errorf("level = %v, want Warn", rec.Level)
	}

	var text string
	rec.Attrs(func(a slog.Attr) bool {
		text += a.Value.String()
		return true
	})
	if !strings.Contains(text, "export blew up") {
		t.Errorf("record does not carry the SDK error: %q", text)
	}
}

// Setup cannot report an unreachable or nonsensical collector: otlptracehttp.New
// never dials. That is why TRACING_ENDPOINT carries http_url in config — this
// test locks the gap so nobody later deletes that tag believing Setup covers it
func TestSetupCannotDetectABrokenEndpoint(t *testing.T) {
	silenceLogs(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Enabled:     true,
		Endpoint:    "http://127.0.0.1:9",
		SampleRatio: 1,
	}, appConfig())
	if err != nil {
		t.Fatalf("Setup on a dead endpoint = %v, want nil: if this now fails, the "+
			"http_url tag in config may be redundant and this test should say so", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), flushBudget)
	defer cancel()
	_ = shutdown(ctx)
}

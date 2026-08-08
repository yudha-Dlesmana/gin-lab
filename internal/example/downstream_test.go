package example

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"
	"gin-boilerplate/internal/http/response"
	"gin-boilerplate/internal/httpclient"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func outboundConfig() config.OutboundConfig {
	return config.OutboundConfig{
		Timeout:         2 * time.Second,
		MaxAttempts:     1,
		RetryBaseDelay:  time.Millisecond,
		BreakerFailures: 2,
		BreakerReset:    time.Minute,
	}
}

func downstreamTo(t *testing.T, h http.Handler, cfg config.OutboundConfig) *Downstream {
	t.Helper()

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	client := httpclient.New(cfg, srv.URL)
	t.Cleanup(func() { _ = client.Close() })

	return NewDownstream(client)
}

func TestCounterPeersReadsTheTotalTheRouterActuallyWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	engine.GET("/examples", func(c *gin.Context) {
		response.Paginated(c, []Response{}, response.Meta{Page: 1, Size: 20, Total: 42})
	})

	total, err := downstreamTo(t, engine, outboundConfig()).CounterPeers(context.Background())
	if err != nil {
		t.Fatalf("CounterPeers: %v", err)
	}
	if total != 42 {
		t.Errorf("total = %d, want 42: peerEnvelope no longer matches response.Meta", total)
	}
}

func TestAPeerOutageIsReportedAs503(t *testing.T) {
	d := downstreamTo(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "database is on fire", http.StatusServiceUnavailable)
	}), outboundConfig())

	_, err := d.CounterPeers(context.Background())

	var appErr *apperror.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %T, want *apperror.Error", err)
	}
	if appErr.Code != apperror.CodeUnavailable {
		t.Errorf("code = %q, want %q", appErr.Code, apperror.CodeUnavailable)
	}
	if appErr.HTTPStatus() != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", appErr.HTTPStatus(), http.StatusServiceUnavailable)
	}

	if appErr.Details != nil {
		t.Errorf("Details = %v, want nil: the peer's body must not reach our client",
			appErr.Details)
	}
	if !strings.Contains(err.Error(), "database is on fire") {
		t.Errorf("err = %v, want the peer's body on the cause for the log", err)
	}
}

func TestAWrongPathIsOurBugNotAnOutage(t *testing.T) {
	d := downstreamTo(t, http.NotFoundHandler(), outboundConfig())

	_, err := d.CounterPeers(context.Background())

	var appErr *apperror.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %T, want *apperror.Error", err)
	}
	if appErr.Code != apperror.CodeInternal {
		t.Errorf("code = %q, want %q: a peer that answered is not unavailable",
			appErr.Code, apperror.CodeInternal)
	}
}

func TestTheBreakerStopsCallingAPeerThatKeepsFailing(t *testing.T) {
	var hits atomic.Int64

	d := downstreamTo(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}), outboundConfig())

	for range 5 {
		if _, err := d.CounterPeers(context.Background()); err == nil {
			t.Fatal("CounterPeers succeeded against a peer answering 503")
		}
	}

	if got := hits.Load(); got != 2 {
		t.Errorf("the peer was called %d times in 5 attempts, want 2: the breaker "+
			"never opened", got)
	}
}

func TestAClientErrorNeverOpensTheBreaker(t *testing.T) {
	var hits atomic.Int64

	d := downstreamTo(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}), outboundConfig())

	for range 5 {
		_, _ = d.CounterPeers(context.Background())
	}

	if got := hits.Load(); got != 5 {
		t.Errorf("the peer was called %d times in 5 attempts, want 5: a 404 tripped "+
			"the breaker", got)
	}
}

func TestTheOutboundRequestCarriesTheTraceAndTheRequestID(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	var seen http.Header
	d := downstreamTo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[],"meta":{"page":1,"size":20,"total":0}}`))
	}), outboundConfig())

	ctx := reqctx.WithRequestID(context.Background(), "req-123")
	ctx, request := otel.GetTracerProvider().Tracer("test").Start(ctx, "GET /api/v1/examples/:id")

	if _, err := d.CounterPeers(ctx); err != nil {
		t.Fatalf("CounterPeers: %v", err)
	}
	request.End()

	if got := seen.Get(middleware.HeaderRequestID); got != "req-123" {
		t.Errorf("%s = %q, want %q", middleware.HeaderRequestID, got, "req-123")
	}

	traceparent := seen.Get("traceparent")
	if traceparent == "" {
		t.Fatal("no traceparent on the outbound request")
	}
	if !strings.Contains(traceparent, request.SpanContext().TraceID().String()) {
		t.Errorf("traceparent = %q, want it to carry trace id %s",
			traceparent, request.SpanContext().TraceID())
	}

	var client sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.SpanKind() == trace.SpanKindClient {
			client = s
			break
		}
	}
	if client == nil {
		t.Fatal("the call produced no client span")
	}
	if client.Parent().SpanID() != request.SpanContext().SpanID() {
		t.Error("the outbound span is not a child of the request that made it, so it " +
			"lands in the trace detached from its caller")
	}
}

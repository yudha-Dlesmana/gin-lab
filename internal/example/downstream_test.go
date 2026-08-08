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

// These run against a real httpclient.Client rather than a fake, because every
// rule below lives in the transport chain, not in Downstream: the status-to-code
// mapping, the retry predicate, the breaker, the outgoing headers. A fake would
// assert only that the wrapper calls JSON.
//
// MaxAttempts is 1 so request counts stay readable — with the default 3 every
// transient status multiplies by three and the breaker arithmetic below stops
// meaning anything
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

// peerEnvelope is a hand-written copy of a shape response.Paginated owns, so the
// two can drift apart silently: rename the json tag on Meta.Total and every
// caller of CounterPeers starts reading zero with no error anywhere. Answering
// from the real writer rather than a literal is what makes that a failure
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

// A peer being down is not this service being broken. The distinction is worth a
// test because it is one predicate deep — isDownstreamFailure — and getting it
// wrong turns every downstream blip into a 500, which pages the wrong team and
// makes this service look like the culprit in every dashboard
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

	// the peer's body is kept on the cause for the 5xx log line, and kept out of
	// Details, which response.Error copies straight into the client's envelope
	if appErr.Details != nil {
		t.Errorf("Details = %v, want nil: the peer's body must not reach our client",
			appErr.Details)
	}
	if !strings.Contains(err.Error(), "database is on fire") {
		t.Errorf("err = %v, want the peer's body on the cause for the log", err)
	}
}

// 404 is the shape that separates the two predicates. The peer answered, so it
// is not unavailable — the URL is wrong, which is our misconfiguration and
// belongs in a 500. Reporting it as 503 would tell an operator to wait for a
// peer that will never start working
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

// The reason the client exists. Without the breaker every request keeps paying
// the full timeout against a peer that is already known to be down, and the
// queue that builds up behind it is how one dead dependency takes this service
// with it.
//
// Counting requests at the peer is the only way to see it: from the caller's
// side an open breaker and a real failure are the same error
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

	// BreakerFailures is 2 and BreakerReset a minute, so calls three to five
	// never leave the process
	if got := hits.Load(); got != 2 {
		t.Errorf("the peer was called %d times in 5 attempts, want 2: the breaker "+
			"never opened", got)
	}
}

// A 4xx the peer meant is not a failure of the peer. Letting it count would open
// the breaker on a bad request of ours and then deny the calls that were fine —
// the failure mode is worse than the one the breaker is there to prevent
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

// Both headers come from transports the module never names, so both are lost
// silently: the trace simply stops at this service's own span, and the peer's
// log lines carry a request id nobody can join to ours.
//
// With EXAMPLE_DOWNSTREAM_URL pointed at this service, the inner request is one
// this service also serves — so these two headers are what make the whole
// round trip readable as a single request in Jaeger and in the log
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

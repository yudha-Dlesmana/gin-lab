package httpclient

import (
	"net/http"
	"strings"
	"testing"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// The gap this whole package closes. reqctx carries the request ID inbound;
// without this header the correlation chain ends at the first hop and every
// log line downstream belongs to a different, unrelated id.
//
// The constant is middleware.HeaderRequestID rather than a literal on purpose:
// the header is now read on the way in and written on the way out, and two
// spellings of it would be a bug nothing catches.
func TestRequestIDFromContextReachesTheDownstream(t *testing.T) {
	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	ctx := reqctx.WithRequestID(t.Context(), "abc123")
	if err := newClient(srv.URL).JSON(ctx, http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	calls := cap.all()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if got := calls[0].header.Get(middleware.HeaderRequestID); got != "abc123" {
		t.Errorf("%s = %q, want abc123", middleware.HeaderRequestID, got)
	}
}

// No id in context means no header, not an empty one. An empty X-Request-Id
// arriving at the next service is worse than none: its own middleware
// sanitises it back to "" and mints a fresh id, which is what would have
// happened anyway — but the empty header makes it look like we sent something.
func TestNoRequestIDInContextSendsNoHeader(t *testing.T) {
	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	calls := cap.all()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if _, ok := calls[0].header[middleware.HeaderRequestID]; ok {
		t.Errorf("%s was sent with no id in context", middleware.HeaderRequestID)
	}
}

// Every attempt has to carry it, not just the first. A retried call whose
// second attempt is anonymous is the case where correlation matters most —
// the first attempt failed and somebody is reading the downstream's logs to
// find out why.
//
// Note what this does *not* prove. If the retry loop already hands each
// attempt its own clone, a transport further down that writes onto the request
// it was given is harmless, and mutation-testing that Clone away leaves this
// test green even under -race. The Clone in the header transport is the second
// lock on the same door: it only matters the day retry stops cloning.
func TestRequestIDIsPresentOnEveryAttempt(t *testing.T) {
	srv, cap := serve(t, status)

	ctx := reqctx.WithRequestID(t.Context(), "abc123")
	_ = newClient(srv.URL).JSON(ctx, http.MethodGet, "/status/500", nil, nil)

	calls := cap.all()
	if len(calls) != 3 {
		t.Fatalf("attempts = %d, want 3", len(calls))
	}
	for i, c := range calls {
		if got := c.header.Get(middleware.HeaderRequestID); got != "abc123" {
			t.Errorf("attempt %d: %s = %q, want abc123", i+1, middleware.HeaderRequestID, got)
		}
	}
}

// otelhttp injects nothing on its own. Verified against v0.69.0: with neither
// global set the downstream sees no traceparent, with only a propagator set it
// still sees none, and only once a TracerProvider exists does the header
// appear. tracing.Setup returns early when TRACING_ENABLED is false and sets
// neither, so on a service with tracing off this header is simply absent —
// which is exactly why X-Request-Id above is the load-bearing one and not a
// nicety on top of traceparent.
//
// Both halves live in one test because they assert on process globals and
// would otherwise depend on test order.
func TestTraceparentNeedsBothGlobalsSet(t *testing.T) {
	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	client := newClient(srv.URL)

	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
	if got := cap.all()[0].header.Get("traceparent"); got != "" {
		t.Errorf("traceparent = %q before any provider is set, want empty", got)
	}

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exporter),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	t.Cleanup(func() { _ = tp.Shutdown(t.Context()) })

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	got := cap.all()[1].header.Get("traceparent")
	if !strings.HasPrefix(got, "00-") {
		t.Errorf("traceparent = %q, want a W3C traceparent once both globals are set", got)
	}
	if len(exporter.GetSpans()) != 1 {
		t.Errorf("spans = %d, want 1", len(exporter.GetSpans()))
	}
}

// Where otelhttp sits *between* retry and the base transport matters too, and
// counting spans per attempt does not pin it: moving otelhttp outside the
// breaker but still inside retry keeps three attempts at three spans.
//
// The order the design settled on is retry → breaker → X-Request-Id →
// otelhttp → base, and its observable consequence is this: a call the breaker
// refuses never reaches otelhttp, so it produces no span at all. If that ever
// becomes the wrong trade — rejected calls are arguably worth seeing in a
// trace — this test is what tells you the order changed, rather than the order
// drifting silently.
func TestARejectedCallProducesNoSpan(t *testing.T) {
	srv, cap := serve(t, status)

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exporter),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	t.Cleanup(func() { _ = tp.Shutdown(t.Context()) })

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
		c.BreakerFailures = 1
	})

	// One real call trips the circuit and leaves one span behind.
	_ = client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)
	if cap.len() != 1 {
		t.Fatalf("requests reaching the server = %d, want 1", cap.len())
	}
	if got := len(exporter.GetSpans()); got != 1 {
		t.Fatalf("spans after the first call = %d, want 1", got)
	}

	// The next one never leaves the process, so nothing should be recorded.
	_ = client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)

	if got := cap.len(); got != 1 {
		t.Fatalf("requests reaching the server = %d, want it to stay 1", got)
	}
	if got := len(exporter.GetSpans()); got != 1 {
		t.Errorf("spans = %d, want it to stay 1 — otelhttp is no longer inside the breaker", got)
	}
}

// otelhttp innermost, so each attempt is its own span. Measured both ways
// round against v0.69.0: innermost gives 3 spans for 3 attempts, wrapping the
// retry loop instead gives 1 — and one span covering three attempts hides the
// only thing worth seeing when a downstream misbehaves.
//
// This is the test that fails if the chain is ever reordered.
func TestEachAttemptGetsItsOwnSpan(t *testing.T) {
	srv, cap := serve(t, status)

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exporter),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	t.Cleanup(func() { _ = tp.Shutdown(t.Context()) })

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	_ = newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)

	if got := cap.len(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	if got := len(exporter.GetSpans()); got != 3 {
		t.Errorf("spans = %d, want 3 — one per attempt", got)
	}
}

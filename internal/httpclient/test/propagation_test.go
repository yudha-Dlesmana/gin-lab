package httpclient_test

import (
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestRequestIDFromContextReachesTheDownstream(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	ctx := reqctx.WithRequestID(t.Context(), "abc123")
	if err := newClient(srv.URL).JSON(ctx, http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	calls := capt.all()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if got := calls[0].header.Get(middleware.HeaderRequestID); got != "abc123" {
		t.Errorf("%s = %q, want abc123", middleware.HeaderRequestID, got)
	}
}

func TestNoRequestIDInContextSendsNoHeader(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	calls := capt.all()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if _, ok := calls[0].header[middleware.HeaderRequestID]; ok {
		t.Errorf("%s was sent with no id in context", middleware.HeaderRequestID)
	}
}

func TestRequestIDIsPresentOnEveryAttempt(t *testing.T) {
	srv, capt := serve(t, status)

	ctx := reqctx.WithRequestID(t.Context(), "abc123")
	_ = newClient(srv.URL).JSON(ctx, http.MethodGet, "/status/500", nil, nil)

	calls := capt.all()
	if len(calls) != 3 {
		t.Fatalf("attempts = %d, want 3", len(calls))
	}
	for i, c := range calls {
		if got := c.header.Get(middleware.HeaderRequestID); got != "abc123" {
			t.Errorf("attempt %d: %s = %q, want abc123", i+1, middleware.HeaderRequestID, got)
		}
	}
}

func TestTraceparentNeedsBothGlobalsSet(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	client := newClient(srv.URL)

	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
	if got := capt.all()[0].header.Get("traceparent"); got != "" {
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

	got := capt.all()[1].header.Get("traceparent")
	if !strings.HasPrefix(got, "00-") {
		t.Errorf("traceparent = %q, want a W3C traceparent once both globals are set", got)
	}
	if len(exporter.GetSpans()) != 1 {
		t.Errorf("spans = %d, want 1", len(exporter.GetSpans()))
	}
}

func TestARejectedCallProducesNoSpan(t *testing.T) {
	srv, capt := serve(t, status)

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

	_ = client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)
	if capt.len() != 1 {
		t.Fatalf("requests reaching the server = %d, want 1", capt.len())
	}
	if got := len(exporter.GetSpans()); got != 1 {
		t.Fatalf("spans after the first call = %d, want 1", got)
	}

	_ = client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)

	if got := capt.len(); got != 1 {
		t.Fatalf("requests reaching the server = %d, want it to stay 1", got)
	}
	if got := len(exporter.GetSpans()); got != 1 {
		t.Errorf("spans = %d, want it to stay 1 — otelhttp is no longer inside the breaker", got)
	}
}

func TestEachAttemptGetsItsOwnSpan(t *testing.T) {
	srv, capt := serve(t, status)

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exporter),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	t.Cleanup(func() { _ = tp.Shutdown(t.Context()) })

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	_ = newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)

	if got := capt.len(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	if got := len(exporter.GetSpans()); got != 3 {
		t.Errorf("spans = %d, want 3 — one per attempt", got)
	}
}

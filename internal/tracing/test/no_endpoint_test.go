package tracing_test

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"gin-boilerplate/internal/config"
	. "gin-boilerplate/internal/tracing"
)

const (
	inboundTraceID = "0af7651916cd43dd8448eb211c80319c"
	sampledParent  = "00-" + inboundTraceID + "-b7ad6b7169203331-01"
)

// setupWithoutAnEndpoint clears the global propagator first. Every other test in this package
// installs one, and the globals outlive the test that set them: without this, a Setup that never
// reached SetTextMapPropagator would still find a working propagator and the test below would
// pass on a leftover.
func setupWithoutAnEndpoint(t *testing.T, rec Recorder) Shutdown {
	t.Helper()
	silenceLogs(t)

	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Endpoint:    "",
		SampleRatio: 0,
	}, appConfig(), rec)
	if err != nil {
		t.Fatalf("Setup with an empty endpoint = %v, want nil: an unset TRACING_ENDPOINT is a "+
			"valid configuration once sampling is off, so it must not stop the boot", err)
	}
	if shutdown == nil {
		t.Fatal("Setup returned a nil Shutdown: app.New appends it to the closers without " +
			"checking, so the first shutdown panics instead of flushing")
	}

	return shutdown
}

func TestAnUnsetEndpointStillContinuesAnIncomingTrace(t *testing.T) {
	shutdown := setupWithoutAnEndpoint(t, nil)
	t.Cleanup(func() { _ = shutdown(context.Background()) })

	ctx := otel.GetTextMapPropagator().Extract(context.Background(), propagation.MapCarrier{
		"traceparent": sampledParent,
	})
	ctx, span := otel.Tracer("test").Start(ctx, "GET /ping")
	defer span.End()

	out := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, out)

	header := out.Get("traceparent")
	if header == "" {
		t.Fatal("no traceparent is injected without an endpoint: the branch that skips the " +
			"exporter skipped SetTextMapPropagator with it, so every outbound call now starts a " +
			"trace of its own and nothing links them")
	}
	if !strings.Contains(header, inboundTraceID) {
		t.Errorf("traceparent = %q, want the inbound trace id %s: the trace restarts at this "+
			"service", header, inboundTraceID)
	}
	if !strings.HasSuffix(header, "-01") {
		t.Errorf("traceparent = %q, want the sampled flag kept: a Drop decision clears it "+
			"(sdk/trace/tracer.go:126), so every service downstream reads sampled=0 and stops "+
			"exporting — this service goes quiet and takes the rest of the trace with it", header)
	}
}

func TestAnUnsetEndpointExportsNothingEvenForASampledParent(t *testing.T) {
	rec := &exportRecorder{}
	shutdown := setupWithoutAnEndpoint(t, rec)

	ctx := otel.GetTextMapPropagator().Extract(context.Background(), propagation.MapCarrier{
		"traceparent": sampledParent,
	})
	_, span := otel.Tracer("test").Start(ctx, "GET /ping")
	if !span.IsRecording() {
		t.Error("a span from a sampled parent is not recording: the sampler was swapped for " +
			"NeverSample, which is also what clears the flag on the way out")
	}
	span.End()

	flushCtx, cancel := context.WithTimeout(context.Background(), flushBudget)
	defer cancel()
	if err := shutdown(flushCtx); err != nil {
		t.Fatalf("shutdown without an endpoint = %v, want nil: the only processor registered "+
			"here is the counting one, which has no batch to flush, and app.New treats a "+
			"closer error as a failed shutdown", err)
	}

	if calls, spans, _ := rec.read(); calls != 0 || spans != 0 {
		t.Errorf("the exporter ran %d times over %d spans with no endpoint configured: an OTLP "+
			"client was built anyway, aimed at whatever an empty URL resolves to", calls, spans)
	}
	if got := rec.readRecorded(); got != 1 {
		t.Errorf("recorded spans = %d with no endpoint, want 1: this is the configuration the "+
			"counter exists for — the service records a span handed to it and ships nothing, "+
			"so recorded above exported is the gap where its work belongs in the trace", got)
	}
}

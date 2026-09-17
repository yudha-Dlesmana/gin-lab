package tracing_test

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"

	"gin-boilerplate/internal/config"
	. "gin-boilerplate/internal/tracing"
)

// sampledRun sets tracing up at an explicit ratio, emits the named spans, and flushes. The
// ratio is a parameter here because the counting processor sits behind the sampler: what it
// can and cannot see is decided before OnEnd is ever reached.
func sampledRun(t *testing.T, endpoint string, ratio float64, rec Recorder, spans ...string) {
	t.Helper()
	silenceLogs(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Endpoint:    endpoint,
		SampleRatio: ratio,
	}, appConfig(), rec)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	for _, name := range spans {
		emit(name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), flushBudget)
	defer cancel()

	_ = shutdown(ctx)
}

func TestEveryRecordedSpanIsCounted(t *testing.T) {
	srv, _ := collector(t)

	rec := &exportRecorder{}
	sampledRun(t, srv.URL, 1, rec, "GET /a", "GET /b", "GET /c")

	if got := rec.readRecorded(); got != 3 {
		t.Errorf("recorded spans = %d, want 3: the counting processor must move once per span, "+
			"not once per batch — a per-batch count cannot be subtracted from the exported "+
			"total to find the spans that went missing", got)
	}
}

func TestADroppedSpanIsNeverCounted(t *testing.T) {
	srv, _ := collector(t)

	rec := &exportRecorder{}
	sampledRun(t, srv.URL, 0, rec, "GET /a", "GET /b")

	if got := rec.readRecorded(); got != 0 {
		t.Errorf("recorded spans = %d at ratio 0, want 0: a Drop decision returns a "+
			"nonRecordingSpan whose End() is empty (sdk/trace/tracer.go:130), so OnEnd never "+
			"runs. A count above zero means the sampler is no longer wired to SampleRatio",
			got)
	}
}

// The counter sits in front of the exporter, so a collector that refuses the batch must not
// change it. That is what makes recorded minus exported-ok a measure of loss rather than a
// measure of collector health, which tracing_spans_exported_total already reports.
func TestARefusedExportLeavesTheRecordedCountAlone(t *testing.T) {
	rec := &exportRecorder{}
	sampledRun(t, rejectingCollector(t).URL, 1, rec, "GET /a", "GET /b")

	recorded := rec.readRecorded()
	calls, spans, failed := rec.read()

	if recorded != 2 {
		t.Errorf("recorded spans = %d against a collector answering 400, want 2: the count was "+
			"taken after the export instead of before it", recorded)
	}
	if failed == 0 {
		t.Fatalf("failed exports = 0 out of %d calls: this test needs a refused batch to mean "+
			"anything", calls)
	}
	if spans != recorded {
		t.Errorf("exported spans = %d but recorded = %d: with a queue that never filled, every "+
			"recorded span must still reach the exporter — a gap here is the batch processor "+
			"dropping spans, which is the case this metric was added to expose", spans, recorded)
	}
}

func TestANilRecorderLeavesNoProcessorBehind(t *testing.T) {
	silenceLogs(t)
	srv, _ := collector(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Endpoint:    srv.URL,
		SampleRatio: 1,
	}, appConfig(), nil)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), flushBudget)
		defer cancel()
		_ = shutdown(ctx)
	})

	// countingProcessor holds the Recorder as an interface value and calls it unconditionally
	// in OnEnd. Registered with a nil Recorder it would panic here, on the request goroutine,
	// where Recovery is the only thing between it and a 500.
	_, span := otel.Tracer("test").Start(context.Background(), "GET /ping")
	span.End()
}

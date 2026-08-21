package metrics_test

import (
	"errors"
	"testing"

	. "gin-boilerplate/internal/metrics"
)

func exportedSpans(t *testing.T, m *Metrics) map[string]float64 {
	t.Helper()

	out := make(map[string]float64)
	for _, metric := range families(t, m, "tracing_spans_exported_total") {
		for _, l := range metric.GetLabel() {
			if l.GetName() == "result" {
				out[l.GetValue()] = metric.GetCounter().GetValue()
			}
		}
	}

	return out
}

func TestBothExportOutcomesExistBeforeTheFirstBatch(t *testing.T) {
	got := exportedSpans(t, New())

	for _, result := range []string{"ok", "error"} {
		if _, ok := got[result]; !ok {
			t.Errorf("result=%q is absent from a fresh registry: the alert on it reads as no "+
				"data until the first batch ever fails", result)
		}
	}
	if len(got) != 2 {
		t.Errorf("series = %v, want exactly ok and error", got)
	}
}

func TestTraceExportSplitsByOutcome(t *testing.T) {
	m := New()

	m.TraceExport(3, nil)
	m.TraceExport(2, errors.New("post: connection refused"))

	got := exportedSpans(t, m)
	if got["ok"] != 3 {
		t.Errorf("ok = %v, want 3", got["ok"])
	}
	if got["error"] != 2 {
		t.Errorf("error = %v, want 2: a lost batch is counted in spans, because that is what "+
			"went missing from the trace", got["error"])
	}
}

func TestAnEmptyBatchMovesNothing(t *testing.T) {
	m := New()

	m.TraceExport(0, nil)

	if got := exportedSpans(t, m)["ok"]; got != 0 {
		t.Errorf("ok = %v after a zero-span export, want 0", got)
	}
}

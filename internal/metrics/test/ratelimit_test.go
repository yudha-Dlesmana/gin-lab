package metrics_test

import (
	"testing"

	. "gin-boilerplate/internal/metrics"

	dto "github.com/prometheus/client_model/go"
)

func families(t *testing.T, m *Metrics, name string) []*dto.Metric {
	t.Helper()

	gathered, err := m.Registry().Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, f := range gathered {
		if f.GetName() == name {
			return f.GetMetric()
		}
	}

	return nil
}

func decisions(t *testing.T, m *Metrics) map[string]float64 {
	t.Helper()

	out := make(map[string]float64)
	for _, metric := range families(t, m, "ratelimit_decisions_total") {
		for _, l := range metric.GetLabel() {
			if l.GetName() == "result" {
				out[l.GetValue()] = metric.GetCounter().GetValue()
			}
		}
	}

	return out
}

func degraded(t *testing.T, m *Metrics) (float64, bool) {
	t.Helper()

	metric := families(t, m, "ratelimit_degraded")
	if len(metric) == 0 {
		return 0, false
	}

	return metric[0].GetGauge().GetValue(), true
}

func TestEveryDecisionSeriesExistsBeforeTheFirstRequest(t *testing.T) {
	got := decisions(t, New())

	want := []string{"allow", "deny", "error", "canceled", "skipped"}
	for _, result := range want {
		if _, ok := got[result]; !ok {
			t.Errorf("result=%q is absent from a fresh registry: a counter series only appears "+
				"once it first fires, so rate(...{result=%q}[5m]) > 0 reads as no data and the "+
				"alert never evaluates", result, result)
		}
	}
	if len(got) != len(want) {
		t.Errorf("series = %v, want exactly %v", got, want)
	}
}

func TestPreCreatedSeriesStartAtZeroNotAtOne(t *testing.T) {
	for result, v := range decisions(t, New()) {
		if v != 0 {
			t.Errorf("result=%q starts at %v, want 0: pre-creating a series must not count a "+
				"request that never happened", result, v)
		}
	}
}

func TestRateLimitDecisionCountsOnlyItsOwnResult(t *testing.T) {
	m := New()

	m.RateLimitDecision("error")
	m.RateLimitDecision("error")
	m.RateLimitDecision("allow")

	got := decisions(t, m)
	if got["error"] != 2 {
		t.Errorf("error = %v, want 2", got["error"])
	}
	if got["allow"] != 1 {
		t.Errorf("allow = %v, want 1", got["allow"])
	}
	if got["deny"] != 0 || got["canceled"] != 0 {
		t.Errorf("untouched results moved: %v", got)
	}
}

func TestTheDegradedGaugeIsExposedBeforeAnythingFails(t *testing.T) {
	got, ok := degraded(t, New())
	if !ok {
		t.Fatal("ratelimit_degraded is not in the scrape until it first flips, so a dashboard " +
			"cannot tell a healthy limiter from a service that never registered the gauge")
	}
	if got != 0 {
		t.Errorf("ratelimit_degraded = %v on a fresh registry, want 0", got)
	}
}

func TestRateLimitDegradedTracksBothDirections(t *testing.T) {
	m := New()

	m.RateLimitDegraded(true)
	if got, _ := degraded(t, m); got != 1 {
		t.Fatalf("ratelimit_degraded = %v after an outage, want 1", got)
	}

	m.RateLimitDegraded(false)
	if got, _ := degraded(t, m); got != 0 {
		t.Errorf("ratelimit_degraded = %v after recovery, want 0: a gauge that only rises is a "+
			"latch, and the alert outlives the outage", got)
	}
}

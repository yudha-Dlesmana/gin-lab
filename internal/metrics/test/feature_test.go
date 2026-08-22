package metrics_test

import (
	"strings"
	"testing"

	. "gin-boilerplate/internal/metrics"
)

func featureGauges(t *testing.T, m *Metrics) map[string]float64 {
	t.Helper()

	out := make(map[string]float64)
	for _, metric := range families(t, m, "app_feature_enabled") {
		for _, l := range metric.GetLabel() {
			if l.GetName() == "feature" {
				out[l.GetValue()] = metric.GetGauge().GetValue()
			}
		}
	}

	return out
}

func TestEveryFeatureSeriesExistsBeforeAnythingSetsIt(t *testing.T) {
	got := featureGauges(t, New())

	if len(got) != len(AllFeatures) {
		t.Fatalf("series = %v, want one per feature in AllFeatures (%v)", got, AllFeatures)
	}
	for _, f := range AllFeatures {
		v, ok := got[string(f)]
		if !ok {
			t.Errorf("%q is absent from a fresh registry: wiring that forgets to call "+
				"SetFeatureEnabled would leave no series at all, and a missing series reads "+
				"as no data instead of as a feature that is off", f)
		}
		if v != 0 {
			t.Errorf("%q starts at %v, want 0: a feature must never read as enabled before "+
				"anything enabled it", f, v)
		}
	}
}

func TestAnEnabledFeatureReadsAsOne(t *testing.T) {
	m := New()

	for _, f := range AllFeatures {
		m.SetFeatureEnabled(f, true)
	}

	for name, v := range featureGauges(t, m) {
		if v != 1 {
			t.Errorf("%q = %v after being enabled, want 1: reading 0 while the feature is live "+
				"fires the alert forever, and an alert that always fires gets silenced before "+
				"the day it is true", name, v)
		}
	}
}

func TestAFeatureCanBeTurnedBackOff(t *testing.T) {
	m := New()

	m.SetFeatureEnabled(FeatureAuth, true)
	m.SetFeatureEnabled(FeatureAuth, false)

	if got := featureGauges(t, m)[string(FeatureAuth)]; got != 0 {
		t.Errorf("%q = %v, want 0", FeatureAuth, got)
	}
}

func TestFeaturesDoNotShareOneSeries(t *testing.T) {
	m := New()

	m.SetFeatureEnabled(FeatureAuth, true)

	got := featureGauges(t, m)
	if got[string(FeatureAuth)] != 1 {
		t.Fatalf("%q = %v, want 1", FeatureAuth, got[string(FeatureAuth)])
	}
	for _, f := range []Feature{FeatureRateLimit, FeatureRabbitMQ} {
		if got[string(f)] != 0 {
			t.Errorf("%q = %v after only %q was enabled, want 0: the label is not reaching the "+
				"gauge and every feature is writing the same series", f, got[string(f)], FeatureAuth)
		}
	}
}

func TestFeatureLabelsAreTheStringsTheAlertsQuery(t *testing.T) {
	queried := alertedFeatures(t)
	exposed := featureGauges(t, New())

	for name := range exposed {
		if !queried[name] {
			t.Errorf("feature=%q is exposed but no rule in prometheusrule.yaml matches it: the "+
				"gauge is scraped and read by nobody, so the feature can be switched off in "+
				"production without anything saying so", name)
		}
	}
	for name := range queried {
		if _, ok := exposed[name]; !ok {
			t.Errorf("prometheusrule.yaml matches feature=%q but nothing exposes it: Prometheus "+
				"compares label values exactly, so this rule can never fire and reads as healthy", name)
		}
	}
}

func TestFeatureLabelsCarryNoStrayWhitespace(t *testing.T) {
	for _, f := range AllFeatures {
		if name := string(f); strings.TrimSpace(name) != name {
			t.Errorf("feature %q has padding: it survives gofmt, it survives review, and it "+
				"turns feature=%q into a query that matches nothing",
				name, strings.TrimSpace(name))
		}
	}
}

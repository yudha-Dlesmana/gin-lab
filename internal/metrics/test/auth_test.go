package metrics_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"gin-boilerplate/internal/auth"
	. "gin-boilerplate/internal/metrics"
)

// reasonLabels is the closed set the middleware can emit, taken from the constants themselves
// rather than retyped. A constant renamed on one side only shows up here as a series the
// registry never pre-created.
var reasonLabels = []string{
	auth.ReasonMissing,
	auth.ReasonMalformed,
	auth.ReasonSignature,
	auth.ReasonAudience,
	auth.ReasonIssuer,
	auth.ReasonExpired,
	auth.ReasonOther,
}

func rejections(t *testing.T, m *Metrics) map[string]float64 {
	t.Helper()

	out := make(map[string]float64)
	for _, metric := range families(t, m, "auth_rejections_total") {
		for _, l := range metric.GetLabel() {
			if l.GetName() == "reason" {
				out[l.GetValue()] = metric.GetCounter().GetValue()
			}
		}
	}

	return out
}

func TestEveryRejectionReasonExistsBeforeTheFirstRequest(t *testing.T) {
	got := rejections(t, New())

	for _, reason := range reasonLabels {
		if _, ok := got[reason]; !ok {
			t.Errorf("reason=%q is absent from a fresh registry: a counter series is only born "+
				"with its first increment, so the alert over it reads as no data until the day "+
				"it fires — which is the day you need the history", reason)
		}
	}
	if len(got) != len(reasonLabels) {
		t.Errorf("series = %v, want exactly %v: an extra series means the middleware emits a "+
			"label this list does not know about", got, reasonLabels)
	}
}

func TestPreCreatedRejectionSeriesStartAtZero(t *testing.T) {
	for reason, v := range rejections(t, New()) {
		if v != 0 {
			t.Errorf("reason=%q starts at %v, want 0", reason, v)
		}
	}
}

func TestARejectionIsCountedUnderTheReasonItWasGiven(t *testing.T) {
	m := New()
	m.AuthRejected(auth.ReasonAudience)
	m.AuthRejected(auth.ReasonAudience)
	m.AuthRejected(auth.ReasonExpired)

	got := rejections(t, m)
	if got[auth.ReasonAudience] != 2 {
		t.Errorf("reason=%q = %v, want 2", auth.ReasonAudience, got[auth.ReasonAudience])
	}
	if got[auth.ReasonExpired] != 1 {
		t.Errorf("reason=%q = %v, want 1", auth.ReasonExpired, got[auth.ReasonExpired])
	}
	if got[auth.ReasonMissing] != 0 {
		t.Errorf("reason=%q moved without being recorded", auth.ReasonMissing)
	}
}

var reasonSelector = regexp.MustCompile(`auth_rejections_total\{reason=~"([^"]*)"\}`)

// The alert selects reasons by name. PromQL anchors `=~` on the whole label value, so a selector
// naming a reason this service never emits matches nothing at all — the rule evaluates forever
// and never fires, which looks exactly like a service that is behaving.
func TestEveryReasonTheAlertSelectsIsOneTheServiceEmits(t *testing.T) {
	matches := reasonSelector.FindAllStringSubmatch(ruleFile(t), -1)
	if len(matches) == 0 {
		t.Fatal("no auth_rejections_total{reason=~...} selector in prometheusrule.yaml: either " +
			"the alert was dropped or the metric was renamed on one side only")
	}

	for _, m := range matches {
		for _, reason := range strings.Split(m[1], "|") {
			if !slices.Contains(reasonLabels, reason) {
				t.Errorf("the alert selects reason=%q, which no auth.Reason* constant produces "+
					"(have %v): the rule can never match a series", reason, reasonLabels)
			}
		}
	}
}

// Guards the other direction of the same drift: the registry is what Prometheus scrapes, so a
// constant that never reaches MustRegister's pre-created set is a series that appears late.
func TestTheRegistryKnowsEveryReasonConstant(t *testing.T) {
	exposed := rejections(t, New())

	for _, reason := range reasonLabels {
		if _, ok := exposed[reason]; !ok {
			t.Errorf("auth.Reason* constant %q is missing from the pre-created series in "+
				"metrics.New: the two lists are written out separately and nothing else compares "+
				"them", reason)
		}
	}
}

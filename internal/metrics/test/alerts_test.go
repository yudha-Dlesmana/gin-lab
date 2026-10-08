package metrics_test

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/metrics"
)

var featureQuery = regexp.MustCompile(`app_feature_enabled\{feature="([^"]*)"\}`)

func moduleRoot(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod found above %s", dir)
		}
		dir = parent
	}
}

func ruleFile(t *testing.T) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "deploy", "prometheusrule.yaml"))
	if err != nil {
		t.Fatalf("read prometheusrule.yaml: %v", err)
	}

	return string(raw)
}

func alertedFeatures(t *testing.T) map[string]bool {
	t.Helper()

	out := make(map[string]bool)
	for _, m := range featureQuery.FindAllStringSubmatch(ruleFile(t), -1) {
		out[m[1]] = true
	}
	if len(out) == 0 {
		t.Fatal("no app_feature_enabled query in prometheusrule.yaml: either the metric was " +
			"renamed on one side only, or this test stopped reading the file it is about")
	}

	return out
}

// appMetric matches the metric names this service owns. Every PromQL function and keyword in
// the rule file is a bare word or carries no prefix of ours, so nothing else can match.
var appMetric = regexp.MustCompile(`\b(?:app|auth|http|ratelimit|tracing|messaging)_[a-z_]+\b`)

// alertedMetrics exist to be alerted on. Nobody reads a counter of refused exports or
// dead-lettered messages by hand: the series is published, and a rule is what turns it into
// something a person hears about. A rule deleted on one side leaves the counter scraped and
// read by nobody, which is exactly how the export alert went missing while the suite stayed green.
var alertedMetrics = []string{
	"ratelimit_decisions_total",
	"ratelimit_degraded",
	"tracing_spans_exported_total",
	"messaging_published_total",
	"messaging_consumed_total",
	"auth_rejections_total",
}

// exposedMetrics gathers what a pod publishes once it is serving. The request matters: a Vec
// with no children is absent from a scrape entirely, and http_request_duration_seconds stays
// empty until something has been served.
func exposedMetrics(t *testing.T) map[string]bool {
	t.Helper()
	gin.SetMode(gin.TestMode)

	m := New()
	engine := recorded(m)
	engine.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
	get(engine, http.MethodGet, "/ping")

	gathered, err := m.Registry().Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}

	out := make(map[string]bool, len(gathered))
	for _, f := range gathered {
		out[f.GetName()] = true
	}

	return out
}

func TestEveryOutcomeMetricIsQueriedByAnAlert(t *testing.T) {
	raw := ruleFile(t)

	for _, name := range alertedMetrics {
		if !strings.Contains(raw, name) {
			t.Errorf("%s is exposed but no rule in prometheusrule.yaml queries it: the outcome it "+
				"counts reaches Prometheus and stops there, so the failure it was added for "+
				"passes unnoticed", name)
		}
	}
}

func TestEveryMetricTheAlertsNameIsOneThisServiceExposes(t *testing.T) {
	exposed := exposedMetrics(t)

	for _, name := range appMetric.FindAllString(ruleFile(t), -1) {
		// A histogram is scraped as three families; the alerts query the derived names.
		base := name
		for _, suffix := range []string{"_count", "_sum", "_bucket"} {
			base = strings.TrimSuffix(base, suffix)
		}

		if !exposed[name] && !exposed[base] {
			t.Errorf("prometheusrule.yaml queries %s but this registry exposes no such metric: a "+
				"rule over a name nothing publishes is not an error to Prometheus — it evaluates "+
				"to no data forever, and an alert that can never fire looks exactly like one that "+
				"never needed to", name)
		}
	}
}

package metrics_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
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

func alertedFeatures(t *testing.T) map[string]bool {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "deploy", "prometheusrule.yaml"))
	if err != nil {
		t.Fatalf("read prometheusrule.yaml: %v", err)
	}

	out := make(map[string]bool)
	for _, m := range featureQuery.FindAllStringSubmatch(string(raw), -1) {
		out[m[1]] = true
	}
	if len(out) == 0 {
		t.Fatal("no app_feature_enabled query in prometheusrule.yaml: either the metric was " +
			"renamed on one side only, or this test stopped reading the file it is about")
	}

	return out
}

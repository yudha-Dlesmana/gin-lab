package app_test

import (
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/metrics"
	"slices"
	"testing"

	. "gin-boilerplate/internal/app"
)

func adminPrefixes(t *testing.T) []string {
	t.Helper()

	a := NewApp(AppSpec{})
	mod, err := a.BuildModules(NewConnections(ConnSpec{}), config.Config{}, metrics.New())
	if err != nil {
		t.Fatalf("buildModules: %v", err)
	}

	prefixes := make([]string, 0, len(mod.Admin()))
	for _, m := range mod.Admin() {
		prefixes = append(prefixes, m.Prefix())
	}

	return prefixes
}

func TestTheAdminListenerCarriesPprof(t *testing.T) {
	got := adminPrefixes(t)

	if !slices.Contains(got, "/debug/pprof") {
		t.Errorf("admin registrars = %v, want /debug/pprof among them: the admin engine runs "+
			"without middleware.Timeout for the sake of pprof's ?seconds=30, so with nothing "+
			"mounted there the exception is paid for and unused", got)
	}
}

func TestTheAdminListenerKeepsHealthAndMetrics(t *testing.T) {
	got := adminPrefixes(t)

	for _, want := range []string{"/health", "/metrics"} {
		if !slices.Contains(got, want) {
			t.Errorf("admin registrars = %v, want %s among them: the Kubernetes probes and the "+
				"scrape target answer on ADMIN_PORT and nowhere else", got, want)
		}
	}
}

package config_test

import (
	"strings"
	"testing"

	. "gin-boilerplate/internal/config"
)

func TestARatioOfZeroNeedsNoCollector(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRACING_SAMPLE_RATIO", "0")

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Tracing.Endpoint != "" {
		t.Errorf("Endpoint = %q, want empty: nobody supplied one, so a value here can only come "+
			"from a default that was meant to be gone", cfg.Tracing.Endpoint)
	}
}

func TestSamplingWithoutACollectorIsRejected(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRACING_SAMPLE_RATIO", "0.5")

	_, err := Load(version)
	if err == nil {
		t.Fatal("Load() = nil with sampling on and no endpoint: the exporter is built against an " +
			"empty URL, every batch fails, and the only sign is a warn line per flush")
	}
	if !strings.Contains(err.Error(), "TRACING_ENDPOINT") {
		t.Errorf("error = %q, want it to name TRACING_ENDPOINT: the operator has to be told which "+
			"variable to fill in, not merely that tracing is wrong", err)
	}
}

// A collector with nothing to sample is not a contradiction: ParentBased hands every inbound
// sampled trace to the exporter regardless of the ratio, so a service that starts no trace of
// its own still needs somewhere to send the ones that arrive.
func TestACollectorWithoutSamplingIsStillValid(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRACING_SAMPLE_RATIO", "0")
	t.Setenv("TRACING_ENDPOINT", "http://tempo:4318")

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v: the rule reads in one direction only — sampling needs an endpoint, "+
			"an endpoint does not need sampling", err)
	}

	if cfg.Tracing.Endpoint != "http://tempo:4318" {
		t.Errorf("Endpoint = %q, want http://tempo:4318", cfg.Tracing.Endpoint)
	}
}

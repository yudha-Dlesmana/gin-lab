package app

import (
	"context"
	"slices"
	"testing"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/messaging"
	"gin-boilerplate/internal/metrics"

	"github.com/gin-gonic/gin"
)

func readinessNames(t *testing.T, c *connections) []string {
	t.Helper()
	gin.SetMode(gin.TestMode)

	a := &App{}
	mod, err := a.buildModules(c, config.Config{}, metrics.New())
	if err != nil {
		t.Fatalf("buildModules: %v", err)
	}
	t.Cleanup(func() {
		for _, closer := range a.closers {
			_ = closer()
		}
	})

	var names []string
	for _, r := range mod.health.Ready(context.Background()).Checks {
		names = append(names, r.Name)
	}

	return names
}

func TestWithoutABrokerNothingProbesOne(t *testing.T) {
	if names := readinessNames(t, &connections{}); slices.Contains(names, "rabbitmq") {
		t.Errorf("checks = %v: with RABBITMQ_ENABLED off there is no connection to probe, and a "+
			"checker over a nil one reports down forever — the pod never becomes ready", names)
	}
}

func TestABrokerConnectionIsProbedForReadiness(t *testing.T) {
	names := readinessNames(t, &connections{rabbit: messaging.New(messaging.Options{})})

	if !slices.Contains(names, "rabbitmq") {
		t.Errorf("checks = %v, want rabbitmq among them: a broker the pod depends on has to be "+
			"able to take it out of rotation", names)
	}
}

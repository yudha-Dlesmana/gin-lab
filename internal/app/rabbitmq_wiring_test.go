package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"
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

func buildWith(t *testing.T, c *connections) modules {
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

	return mod
}

func TestWithoutABrokerNothingIsBuiltToTalkToOne(t *testing.T) {
	mod := buildWith(t, &connections{})

	if mod.publisher != nil {
		t.Error("a publisher was built without a broker: every call on it would fail at the " +
			"first channel, which is a worse error than a nil check at wiring time")
	}
	if mod.consumer != nil {
		t.Error("a consumer was built without a broker")
	}
}

func TestAPublisherIsBuiltAsSoonAsThereIsABroker(t *testing.T) {
	mod := buildWith(t, &connections{rabbit: messaging.New(messaging.Options{})})

	if mod.publisher == nil {
		t.Fatal("no publisher with a broker connected: nothing could ever publish")
	}
}

func TestAConsumerIsNotStartedWithNothingToHandle(t *testing.T) {
	mod := buildWith(t, &connections{rabbit: messaging.New(messaging.Options{})})

	if mod.consumer != nil {
		t.Error("a consumer was built with an empty handler map: it would subscribe to the " +
			"queue and dead-letter every message that arrives, filling the DLQ with work that " +
			"is merely unregistered yet")
	}
}

func TestThePublisherIsClosedOnShutdown(t *testing.T) {
	gin.SetMode(gin.TestMode)

	a := &App{}
	before := len(a.closers)

	if _, err := a.buildModules(
		&connections{rabbit: messaging.New(messaging.Options{})},
		config.Config{},
		metrics.New(),
	); err != nil {
		t.Fatalf("buildModules: %v", err)
	}

	if len(a.closers) != before+1 {
		t.Errorf("closers = %d, want %d: the publisher holds a channel, and a channel nobody "+
			"closes outlives the process it belongs to", len(a.closers), before+1)
	}
	if err := a.closeAll(); err != nil {
		t.Errorf("closeAll: %v", err)
	}
}

func TestDrainingWithoutAConsumerIsImmediate(t *testing.T) {
	a := &App{health: health.NewService()}

	done := make(chan struct{})
	go func() {
		defer close(done)

		a.drain(context.Background())
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("drain blocked with no consumer wired: shutdown would stall for the whole " +
			"SHUTDOWN_TIMEOUT on every deploy that runs without a broker")
	}
}

package app_test

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/app"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"
	"gin-boilerplate/internal/messaging"
	"gin-boilerplate/internal/metrics"
)

// readinessNames only reads which checks exist, but Ready runs them all to get there. The
// connections here carry no *sql.DB, so the Postgres check dereferences nil, health.Service
// recovers the panic and logs it at ERROR with a full stack — correct behaviour, and a line that
// reads like a crash to anyone scanning a failed CI log for the real cause. The log is discarded
// for the duration of the helper.
func readinessNames(t *testing.T, c *Connections) []string {
	t.Helper()
	gin.SetMode(gin.TestMode)

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	a := NewApp(AppSpec{})
	mod, err := a.BuildModules(c, config.Config{}, metrics.New())
	if err != nil {
		t.Fatalf("buildModules: %v", err)
	}
	t.Cleanup(func() {
		for _, closer := range a.Closers() {
			_ = closer()
		}
	})

	var names []string
	for _, r := range mod.Health().Ready(context.Background()).Checks {
		names = append(names, r.Name)
	}

	return names
}

func TestWithoutABrokerNothingProbesOne(t *testing.T) {
	if names := readinessNames(t, NewConnections(ConnSpec{})); slices.Contains(names, "rabbitmq") {
		t.Errorf("checks = %v: with RABBITMQ_ENABLED off there is no connection to probe, and a "+
			"checker over a nil one reports down forever — the pod never becomes ready", names)
	}
}

func TestABrokerConnectionIsProbedForReadiness(t *testing.T) {
	names := readinessNames(t, NewConnections(ConnSpec{Rabbit: messaging.New(messaging.Options{})}))

	if !slices.Contains(names, "rabbitmq") {
		t.Errorf("checks = %v, want rabbitmq among them: a broker the pod depends on has to be "+
			"able to take it out of rotation", names)
	}
}

func buildWith(t *testing.T, c *Connections) Modules {
	t.Helper()
	gin.SetMode(gin.TestMode)

	a := NewApp(AppSpec{})
	mod, err := a.BuildModules(c, config.Config{}, metrics.New())
	if err != nil {
		t.Fatalf("buildModules: %v", err)
	}
	t.Cleanup(func() {
		for _, closer := range a.Closers() {
			_ = closer()
		}
	})

	return mod
}

func TestWithoutABrokerNothingIsBuiltToTalkToOne(t *testing.T) {
	mod := buildWith(t, NewConnections(ConnSpec{}))

	if mod.Publisher() != nil {
		t.Error("a publisher was built without a broker: every call on it would fail at the " +
			"first channel, which is a worse error than a nil check at wiring time")
	}
	if mod.Consumer() != nil {
		t.Error("a consumer was built without a broker")
	}
}

func TestAPublisherIsBuiltAsSoonAsThereIsABroker(t *testing.T) {
	mod := buildWith(t, NewConnections(ConnSpec{Rabbit: messaging.New(messaging.Options{})}))

	if mod.Publisher() == nil {
		t.Fatal("no publisher with a broker connected: nothing could ever publish")
	}
}

// scaffold:drop-begin
func TestAConsumerIsStartedForTheEventsThisServicePublishes(t *testing.T) {
	mod := buildWith(t, NewConnections(ConnSpec{Rabbit: messaging.New(messaging.Options{})}))

	if mod.Consumer() == nil {
		t.Error("no consumer with a broker connected: the queue is bound to every routing key, " +
			"so each request.created this service publishes would sit there with nobody to " +
			"handle it")
	}
}

// scaffold:drop-end

func TestThePublisherIsClosedOnShutdown(t *testing.T) {
	gin.SetMode(gin.TestMode)

	a := NewApp(AppSpec{})
	before := len(a.Closers())

	if _, err := a.BuildModules(
		NewConnections(ConnSpec{Rabbit: messaging.New(messaging.Options{})}),
		config.Config{},
		metrics.New(),
	); err != nil {
		t.Fatalf("buildModules: %v", err)
	}

	if len(a.Closers()) != before+1 {
		t.Errorf("closers = %d, want %d: the publisher holds a channel, and a channel nobody "+
			"closes outlives the process it belongs to", len(a.Closers()), before+1)
	}
	if err := a.CloseAll(); err != nil {
		t.Errorf("closeAll: %v", err)
	}
}

func TestDrainingWithoutAConsumerIsImmediate(t *testing.T) {
	a := NewApp(AppSpec{Health: health.NewService()})

	done := make(chan struct{})
	go func() {
		defer close(done)

		a.Drain(context.Background())
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("drain blocked with no consumer wired: shutdown would stall for the whole " +
			"SHUTDOWN_TIMEOUT on every deploy that runs without a broker")
	}
}

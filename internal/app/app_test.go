package app

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"
)

// app.New needs live Postgres, Redis and MinIO, so nothing here reaches the
// server it assembles. Swapping ReadTimeout and WriteTimeout would compile,
// pass every other test, and only show up as requests cut off mid-body in
// production. Hence four distinct durations: equal values would let a swap
// through unnoticed.
func TestNewServerCarriesEveryHTTPSetting(t *testing.T) {
	cfg := config.HttpConfig{
		ReadHeaderTimeout: 1 * time.Second,
		ReadTimeout:       2 * time.Second,
		WriteTimeout:      3 * time.Second,
		IdleTimeout:       4 * time.Second,
		MaxHeaderBytes:    4096,
	}
	handler := http.NewServeMux()

	srv := newServer(":9999", handler, cfg)

	if srv.Addr != ":9999" {
		t.Errorf("Addr = %q, want %q", srv.Addr, ":9999")
	}
	if srv.Handler != handler {
		t.Error("Handler is not the one that was passed in")
	}

	for name, got := range map[string]time.Duration{
		"ReadHeaderTimeout": srv.ReadHeaderTimeout,
		"ReadTimeout":       srv.ReadTimeout,
		"WriteTimeout":      srv.WriteTimeout,
		"IdleTimeout":       srv.IdleTimeout,
	} {
		want := map[string]time.Duration{
			"ReadHeaderTimeout": cfg.ReadHeaderTimeout,
			"ReadTimeout":       cfg.ReadTimeout,
			"WriteTimeout":      cfg.WriteTimeout,
			"IdleTimeout":       cfg.IdleTimeout,
		}[name]

		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	if srv.MaxHeaderBytes != cfg.MaxHeaderBytes {
		t.Errorf("MaxHeaderBytes = %d, want %d", srv.MaxHeaderBytes, cfg.MaxHeaderBytes)
	}
}

// Zero here is not a harmless default: a server with no ReadTimeout keeps a
// slow-loris connection open forever. The config layer forbids it with
// gtedur=1s, and this pins the other half of that promise, that the value
// actually reaches the server.
func TestNewServerLeavesNoTimeoutUnset(t *testing.T) {
	srv := newServer(":0", http.NewServeMux(), config.HttpConfig{
		ReadHeaderTimeout: time.Second,
		ReadTimeout:       time.Second,
		WriteTimeout:      time.Second,
		IdleTimeout:       time.Second,
		MaxHeaderBytes:    4096,
	})

	for name, got := range map[string]time.Duration{
		"ReadHeaderTimeout": srv.ReadHeaderTimeout,
		"ReadTimeout":       srv.ReadTimeout,
		"WriteTimeout":      srv.WriteTimeout,
		"IdleTimeout":       srv.IdleTimeout,
	} {
		if got == 0 {
			t.Errorf("%s is zero: the field is never assigned", name)
		}
	}
}

func TestCloseAllRunsInReverseOrder(t *testing.T) {
	var order []string

	a := &App{closers: []func() error{
		func() error { order = append(order, "postgres"); return nil },
		func() error { order = append(order, "redis"); return nil },
		func() error { order = append(order, "minio"); return nil },
	}}

	if err := a.closeAll(); err != nil {
		t.Fatalf("closeAll() = %v, want nil", err)
	}

	want := []string{"minio", "redis", "postgres"}
	if !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
}

func TestCloseAllContinuesAfterFailure(t *testing.T) {
	failure := errors.New("close failed")
	closed := 0

	a := &App{closers: []func() error{
		func() error { closed++; return nil },
		func() error { closed++; return failure },
		func() error { closed++; return nil },
	}}

	err := a.closeAll()

	if closed != 3 {
		t.Errorf("close = %d, want 3: failing closer must not stop the rest", closed)
	}
	if !errors.Is(err, failure) {
		t.Errorf("closeAll() = %v, want %v", err, failure)
	}
}

func drainedApp(delay time.Duration) *App {
	return &App{health: health.NewService(), drainDelay: delay}
}

// The delay only controls how long we wait for the load balancer to notice.
// The service is draining either way, so a probe landing mid-shutdown still
// gets the right answer.
func TestDrainMarksTheServiceNotReadyEvenWithoutDelay(t *testing.T) {
	a := drainedApp(0)

	a.drain(context.Background())

	if report := a.health.Ready(context.Background()); report.Status != health.StatusDraining {
		t.Errorf("Ready().Status = %q, want %q", report.Status, health.StatusDraining)
	}
}

func TestDrainWaitsForTheConfiguredDelay(t *testing.T) {
	const delay = 50 * time.Millisecond
	a := drainedApp(delay)

	start := time.Now()
	a.drain(context.Background())

	if elapsed := time.Since(start); elapsed < delay {
		t.Errorf("drain returned after %v, want at least %v", elapsed, delay)
	}
}

// Without this, a shutdown budget that runs out mid-drain would be ignored and
// the process would sleep on until SIGKILL.
func TestDrainStopsWaitingWhenContextIsDone(t *testing.T) {
	a := drainedApp(time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	a.drain(ctx)

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("drain took %v, want it to give up as soon as the context is done", elapsed)
	}
	if report := a.health.Ready(context.Background()); report.Status != health.StatusDraining {
		t.Errorf("Ready().Status = %q, want %q", report.Status, health.StatusDraining)
	}
}

func TestCloseAllIsIdempotent(t *testing.T) {
	calls := 0
	a := &App{closers: []func() error{
		func() error { calls++; return nil },
	}}

	_ = a.closeAll()
	_ = a.closeAll()

	if calls != 1 {
		t.Errorf("closer called %d times, want 1", calls)
	}
}

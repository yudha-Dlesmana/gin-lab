package httpclient_test

import (
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
)

func oneAttempt(c *config.OutboundConfig) {
	c.MaxAttempts = 1
}

func TestOpenBreakerStopsTouchingTheNetwork(t *testing.T) {
	srv, capt := serve(t, status)

	client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
		c.BreakerFailures = 2
	})

	for range 2 {
		if err := client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil); err == nil {
			t.Fatal("JSON() error = nil, want an error")
		}
	}
	if got := capt.len(); got != 2 {
		t.Fatalf("attempts before the trip = %d, want 2", got)
	}

	err := client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)
	if err == nil {
		t.Fatal("JSON() error = nil, want the open breaker")
	}
	if !apperror.IsCode(err, apperror.CodeUnavailable) {
		t.Errorf("error = %v, want %s", err, apperror.CodeUnavailable)
	}
	if got := capt.len(); got != 2 {
		t.Errorf("attempts after the trip = %d, want it to stay 2", got)
	}
}

func TestFailureStatusesCountTowardsTheTrip(t *testing.T) {
	for _, code := range []int{500, 502, 503, 504, 429, 408} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv, capt := serve(t, status)

			client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
				c.BreakerFailures = 2
			})

			for range 3 {
				_ = client.JSON(t.Context(), http.MethodGet, "/status/"+strconv.Itoa(code), nil, nil)
			}

			if got := capt.len(); got != 2 {
				t.Errorf("requests reaching the server = %d, want 2 before the breaker opened", got)
			}
		})
	}
}

func TestClientErrorsDoNotOpenTheBreaker(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 409, 422} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv, capt := serve(t, status)

			client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
				c.BreakerFailures = 2
			})

			for range 5 {
				_ = client.JSON(t.Context(), http.MethodGet, "/status/"+strconv.Itoa(code), nil, nil)
			}

			if got := capt.len(); got != 5 {
				t.Errorf("requests reaching the server = %d, want all 5", got)
			}
		})
	}
}

func TestSuccessResetsTheFailureCount(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)

	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)

			return
		}
		w.WriteHeader(http.StatusOK)
	})

	client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
		c.BreakerFailures = 3
	})

	for range 2 {
		_ = client.JSON(t.Context(), http.MethodGet, "/x", nil, nil)
	}

	fail.Store(false)
	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	fail.Store(true)
	for range 2 {
		_ = client.JSON(t.Context(), http.MethodGet, "/x", nil, nil)
	}

	if got := capt.len(); got != 5 {
		t.Errorf("requests reaching the server = %d, want 5 — the breaker tripped on a non-consecutive run", got)
	}
}

func TestBreakerRecoversAfterTheResetTimeout(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)

	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)

			return
		}
		w.WriteHeader(http.StatusOK)
	})

	client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
		c.BreakerFailures = 2
		c.BreakerReset = 150 * time.Millisecond
	})

	for range 2 {
		_ = client.JSON(t.Context(), http.MethodGet, "/x", nil, nil)
	}
	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); !apperror.IsCode(err, apperror.CodeUnavailable) {
		t.Fatalf("error = %v, want the breaker open", err)
	}
	blocked := capt.len()

	fail.Store(false)
	time.Sleep(250 * time.Millisecond)

	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() after the reset = %v, want nil", err)
	}
	if capt.len() != blocked+1 {
		t.Fatalf("the half-open probe did not reach the server")
	}

	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Errorf("JSON() once recovered = %v, want nil", err)
	}
}

func TestBreakersAreIsolatedPerDownstream(t *testing.T) {
	dead, deadCap := serve(t, status)
	healthy, healthyCap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	trip := func(c *config.OutboundConfig) { c.BreakerFailures = 2 }
	deadClient := newClient(dead.URL, oneAttempt, trip)
	healthyClient := newClient(healthy.URL, oneAttempt, trip)

	for range 4 {
		_ = deadClient.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)
	}
	if got := deadCap.len(); got != 2 {
		t.Fatalf("dead downstream saw %d requests, want 2 before its breaker opened", got)
	}

	for range 4 {
		if err := healthyClient.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
			t.Fatalf("healthy downstream failed: %v", err)
		}
	}
	if got := healthyCap.len(); got != 4 {
		t.Errorf("healthy downstream saw %d requests, want 4", got)
	}
}

func TestRetriesGiveUpImmediatelyOnAnOpenBreaker(t *testing.T) {
	srv, capt := serve(t, status)

	client := newClient(srv.URL, func(c *config.OutboundConfig) {
		c.MaxAttempts = 5
		c.BreakerFailures = 1
		c.RetryBaseDelay = 200 * time.Millisecond
	})

	start := time.Now()
	err := client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)
	elapsed := time.Since(start)

	if !apperror.IsCode(err, apperror.CodeUnavailable) {
		t.Errorf("error = %v, want %s", err, apperror.CodeUnavailable)
	}
	if got := capt.len(); got != 1 {
		t.Errorf("requests reaching the server = %d, want 1", got)
	}

	if elapsed > time.Second {
		t.Errorf("elapsed = %v, want the retries abandoned once the circuit opened", elapsed)
	}
}

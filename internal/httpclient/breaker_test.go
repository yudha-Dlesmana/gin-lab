package httpclient

import (
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
)

// oneAttempt keeps retry out of the way so a call and a breaker failure are
// the same thing. Without it, one JSON call with MaxAttempts=3 records three
// failures and every count below is off by a factor of three.
func oneAttempt(c *config.OutboundConfig) {
	c.MaxAttempts = 1
}

// The breaker exists to stop load reaching a service that is already down.
// Once it is open the request must not leave the process at all — that is the
// whole point, and the only way to see it is that the server stops being hit.
func TestOpenBreakerStopsTouchingTheNetwork(t *testing.T) {
	srv, cap := serve(t, status)

	client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
		c.BreakerFailures = 2
	})

	for range 2 {
		if err := client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil); err == nil {
			t.Fatal("JSON() error = nil, want an error")
		}
	}
	if got := cap.len(); got != 2 {
		t.Fatalf("attempts before the trip = %d, want 2", got)
	}

	err := client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)
	if err == nil {
		t.Fatal("JSON() error = nil, want the open breaker")
	}
	if !apperror.IsCode(err, apperror.CodeUnavailable) {
		t.Errorf("error = %v, want %s", err, apperror.CodeUnavailable)
	}
	if got := cap.len(); got != 2 {
		t.Errorf("attempts after the trip = %d, want it to stay 2", got)
	}
}

// A 5xx is a failure even though RoundTrip returns no error for it. If the
// breaker only counts transport errors it never trips on the most common way
// a downstream fails: answering 500 quickly and forever.
func TestFailureStatusesCountTowardsTheTrip(t *testing.T) {
	for _, code := range []int{500, 502, 503, 504, 429, 408} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv, cap := serve(t, status)

			client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
				c.BreakerFailures = 2
			})

			for range 3 {
				_ = client.JSON(t.Context(), http.MethodGet, "/status/"+strconv.Itoa(code), nil, nil)
			}

			if got := cap.len(); got != 2 {
				t.Errorf("requests reaching the server = %d, want 2 before the breaker opened", got)
			}
		})
	}
}

// A 404 is our mistake, not the downstream's failure. Opening the circuit on
// it would take a healthy service out of use because we asked for a row that
// does not exist — and it would stay out for BreakerReset.
func TestClientErrorsDoNotOpenTheBreaker(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 409, 422} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv, cap := serve(t, status)

			client := newClient(srv.URL, oneAttempt, func(c *config.OutboundConfig) {
				c.BreakerFailures = 2
			})

			for range 5 {
				_ = client.JSON(t.Context(), http.MethodGet, "/status/"+strconv.Itoa(code), nil, nil)
			}

			if got := cap.len(); got != 5 {
				t.Errorf("requests reaching the server = %d, want all 5", got)
			}
		})
	}
}

// A success resets the count. Five failures spread across a week with
// successes in between are not an outage, and treating them as one opens the
// circuit on a service that is fine.
func TestSuccessResetsTheFailureCount(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)

	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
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

	// 2 failures + 1 success + 2 failures. With the count reset by the
	// success, that is never 3 in a row and the breaker is still closed.
	if got := cap.len(); got != 5 {
		t.Errorf("requests reaching the server = %d, want 5 — the breaker tripped on a non-consecutive run", got)
	}
}

// After BreakerReset the circuit has to let a probe through, and a healthy
// answer has to close it again. A breaker that opens and never recovers is
// just an outage with extra steps.
func TestBreakerRecoversAfterTheResetTimeout(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)

	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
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
	blocked := cap.len()

	fail.Store(false)
	time.Sleep(250 * time.Millisecond)

	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() after the reset = %v, want nil", err)
	}
	if cap.len() != blocked+1 {
		t.Fatalf("the half-open probe did not reach the server")
	}

	// Closed again: the next call goes through too.
	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Errorf("JSON() once recovered = %v, want nil", err)
	}
}

// Trap 4. One dead dependency must not take every other one down with it.
// With a Client per downstream that isolation is structural rather than a map
// lookup — this test is what stops a future refactor from quietly moving the
// breaker into something shared.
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

// Retry sits outside the breaker so that a dead service records a failure
// instead of absorbing three attempts first. The visible consequence: once the
// circuit is open the remaining attempts are abandoned immediately rather than
// waiting out the backoff between each one.
func TestRetriesGiveUpImmediatelyOnAnOpenBreaker(t *testing.T) {
	srv, cap := serve(t, status)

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
	if got := cap.len(); got != 1 {
		t.Errorf("requests reaching the server = %d, want 1", got)
	}
	// Four more backoffs at 200ms and up would be well over a second.
	if elapsed > time.Second {
		t.Errorf("elapsed = %v, want the retries abandoned once the circuit opened", elapsed)
	}
}

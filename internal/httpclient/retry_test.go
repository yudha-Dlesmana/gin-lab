package httpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
)

// failing responds with the given status until the nth call, then 200. It is
// how every "recovers on the second attempt" test is written here.
func failing(until int32, code int) (func(http.ResponseWriter, *http.Request), *atomic.Int32) {
	var n atomic.Int32

	return func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) <= until {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(failBody))

			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	}, &n
}

func TestRetriesIdempotentMethodsUpToMaxAttempts(t *testing.T) {
	// MAX_ATTEMPTS counts calls, not retries: 3 means three requests reach the
	// wire, not four. Getting this off by one is invisible until a downstream
	// is down and the load is a third higher than the number in the config.
	for _, method := range []string{
		http.MethodGet, http.MethodHead, http.MethodPut,
		http.MethodDelete, http.MethodOptions,
	} {
		t.Run(method, func(t *testing.T) {
			srv, cap := serve(t, status)

			err := newClient(srv.URL).JSON(t.Context(), method, "/status/500", nil, nil)
			if err == nil {
				t.Fatal("JSON() error = nil, want an error")
			}
			if got := cap.len(); got != 3 {
				t.Errorf("attempts = %d, want 3", got)
			}
		})
	}
}

// Replaying a POST duplicates whatever it created. The downstream cannot tell
// our retry from a second order, and neither can the customer.
func TestDoesNotRetryNonIdempotentMethods(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			srv, cap := serve(t, status)

			err := newClient(srv.URL).JSON(t.Context(), method, "/status/500", payload{ID: "abc"}, nil)
			if err == nil {
				t.Fatal("JSON() error = nil, want an error")
			}
			if got := cap.len(); got != 1 {
				t.Errorf("attempts = %d, want 1", got)
			}
		})
	}
}

func TestRetriesStopAtTheFirstSuccess(t *testing.T) {
	h, _ := failing(1, http.StatusInternalServerError)
	srv, cap := serve(t, h)

	var got payload
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, &got); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
	if cap.len() != 2 {
		t.Errorf("attempts = %d, want 2", cap.len())
	}
	if got.ID != "abc" {
		t.Errorf("decoded = %+v, want the second attempt's body", got)
	}
}

// Retrying a 404 or a 400 only asks the same wrong question again. The only
// 4xx worth repeating are the two that mean "later": 408 and 429.
func TestRetriesOnlyTheStatusesThatCanChange(t *testing.T) {
	tests := map[int]int{
		http.StatusBadRequest:          1,
		http.StatusUnauthorized:        1,
		http.StatusNotFound:            1,
		http.StatusConflict:            1,
		http.StatusUnprocessableEntity: 1,

		http.StatusRequestTimeout:      3,
		http.StatusTooManyRequests:     3,
		http.StatusInternalServerError: 3,
		http.StatusBadGateway:          3,
		http.StatusServiceUnavailable:  3,
	}

	for code, want := range tests {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
				_, _ = w.Write([]byte(failBody))
			})

			_ = newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, nil)

			if got := cap.len(); got != want {
				t.Errorf("attempts = %d, want %d", got, want)
			}
		})
	}
}

// Trap 1, and the reason JSON marshals the body itself. http.NewRequest sets
// GetBody only for *bytes.Buffer, *bytes.Reader and *strings.Reader; hand it
// any other io.Reader and the second attempt sends an empty body with no error
// at all. Verified against the stdlib: a replay without GetBody reaches the
// server as len=0. This test fails the moment the request stops being
// rebuildable.
func TestRequestBodyIsReplayedOnEveryAttempt(t *testing.T) {
	h, _ := failing(2, http.StatusInternalServerError)
	srv, cap := serve(t, h)

	in := payload{ID: "abc", Username: "yudha"}
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodPut, "/users/abc", in, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	calls := cap.all()
	if len(calls) != 3 {
		t.Fatalf("attempts = %d, want 3", len(calls))
	}
	want := `{"id":"abc","username":"yudha"}`
	for i, c := range calls {
		if c.body != want {
			t.Errorf("attempt %d body = %q, want %q", i+1, c.body, want)
		}
	}
}

// Trap 5. Backoff is a guess; Retry-After is the downstream telling us when it
// will be ready. Ignoring it either hammers a service that asked for room or
// waits far longer than it needed.
func TestHonoursRetryAfterInSeconds(t *testing.T) {
	var n atomic.Int32
	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		w.WriteHeader(http.StatusOK)
	})

	start := time.Now()
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
	elapsed := time.Since(start)

	if cap.len() != 2 {
		t.Fatalf("attempts = %d, want 2", cap.len())
	}
	// RetryBaseDelay is 1ms here, so anything close to a second can only have
	// come from the header.
	if elapsed < time.Second {
		t.Errorf("elapsed = %v, want >= 1s from Retry-After", elapsed)
	}
	if elapsed > 3*time.Second {
		t.Errorf("elapsed = %v, want the wait bounded near the header value", elapsed)
	}
}

// Retry-After has two legal forms and the date one is not optional to support:
// a downstream behind a CDN commonly sends it. http.ParseTime is the parser
// for it — verified that it rejects "1" and "garbage" and accepts an HTTP
// date, so "is it a date" and "is it seconds" is a clean either/or.
func TestHonoursRetryAfterAsAnHTTPDate(t *testing.T) {
	var n atomic.Int32
	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", time.Now().Add(2*time.Second).UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		w.WriteHeader(http.StatusOK)
	})

	start := time.Now()
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
	elapsed := time.Since(start)

	if cap.len() != 2 {
		t.Fatalf("attempts = %d, want 2", cap.len())
	}
	// http.TimeFormat has one-second resolution, so "now + 2s" lands anywhere
	// in (1s, 2s] from here. Asserting against 2s would be flaky by exactly
	// the truncation; 1s is the bound the format can actually guarantee.
	if elapsed < time.Second {
		t.Errorf("elapsed = %v, want the HTTP-date form honoured", elapsed)
	}
	if elapsed > 4*time.Second {
		t.Errorf("elapsed = %v, want the wait bounded near the header value", elapsed)
	}
}

// A malformed or hostile Retry-After must fall back to backoff, not park the
// request. "99999" is a legal header value and a denial of service if trusted
// blindly, so the wait is also capped by the caller's context either way.
func TestIgnoresUnusableRetryAfter(t *testing.T) {
	for _, header := range []string{"garbage", "-1", ""} {
		t.Run("header="+header, func(t *testing.T) {
			var n atomic.Int32
			srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				if n.Add(1) == 1 {
					if header != "" {
						w.Header().Set("Retry-After", header)
					}
					w.WriteHeader(http.StatusServiceUnavailable)

					return
				}
				w.WriteHeader(http.StatusOK)
			})

			start := time.Now()
			if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
				t.Fatalf("JSON() error = %v, want nil", err)
			}

			if cap.len() != 2 {
				t.Fatalf("attempts = %d, want 2", cap.len())
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Errorf("elapsed = %v, want the backoff, not a parsed nonsense value", elapsed)
			}
		})
	}
}

// Backoff has to grow. A fixed delay retried three times is three times the
// load on a service that is already struggling, arriving in a tight burst.
//
// The bounds are the jittered ones: each gap lands in [backoff/2, backoff], so
// the first is somewhere in 20-40ms and the second in 40-80ms. Growth is still
// provable because the second window's floor is the first window's ceiling —
// but only weakly, and asserting second > first would flake on the runs where
// both land on 40ms. The floor is the assertion that holds.
func TestBackoffGrowsBetweenAttempts(t *testing.T) {
	srv, cap := serve(t, status)

	client := newClient(srv.URL, func(c *config.OutboundConfig) {
		c.RetryBaseDelay = 40 * time.Millisecond
	})
	_ = client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)

	calls := cap.all()
	if len(calls) != 3 {
		t.Fatalf("attempts = %d, want 3", len(calls))
	}

	first := calls[1].at.Sub(calls[0].at)
	second := calls[2].at.Sub(calls[1].at)

	if first < 20*time.Millisecond {
		t.Errorf("first gap = %v, want >= 20ms (half of a 40ms backoff)", first)
	}
	if second < 40*time.Millisecond {
		t.Errorf("second gap = %v, want >= 40ms: the second backoff doubled to 80ms, "+
			"so even its jittered floor clears the first backoff's ceiling", second)
	}
}

// The floors above are also satisfied by a delay with no jitter at all, so they
// cannot see it disappear. This can: fifty draws off one transport must not all
// come back the same number, and every one of them has to sit inside the window.
//
// Jitter is not a nicety. Without it, every caller that failed in the same
// instant retries in the same instant, and a peer's first breath after an outage
// is the whole fleet arriving together — a second outage caused by the recovery
// from the first
func TestBackoffIsJitteredWithinItsWindow(t *testing.T) {
	const backoff = 100 * time.Millisecond

	tr := retryTransport{baseDelay: backoff}

	seen := make(map[time.Duration]bool)
	for range 50 {
		d := tr.delay(nil, 1)

		if d < backoff/2 || d > backoff {
			t.Fatalf("delay = %v, want within [%v, %v]", d, backoff/2, backoff)
		}
		seen[d] = true
	}

	if len(seen) < 2 {
		t.Errorf("50 draws produced %d distinct delay(s): the backoff is not jittered, "+
			"so every caller retries in lockstep", len(seen))
	}
}

// Trap 2. http.Client.Timeout is a budget for the whole call, so with retries
// living inside the transport one slow attempt eats the next one's. Measured:
// a 250ms Timeout across three 120ms attempts kills the call mid-way through
// the third. The per-attempt deadline has to be its own context.
//
// Here the first attempt hangs past the per-attempt timeout and the second is
// instant. If the timeout were a total budget, there would be no second one.
func TestSlowAttemptDoesNotEatTheNextOne(t *testing.T) {
	var n atomic.Int32
	srv, cap := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			select {
			case <-time.After(2 * time.Second):
			case <-r.Context().Done():
			}

			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	})

	client := newClient(srv.URL, func(c *config.OutboundConfig) {
		c.Timeout = 150 * time.Millisecond
	})

	var got payload
	if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, &got); err != nil {
		t.Fatalf("JSON() error = %v, want nil — the second attempt had its own budget", err)
	}
	if cap.len() != 2 {
		t.Errorf("attempts = %d, want 2", cap.len())
	}
	if got.ID != "abc" {
		t.Errorf("decoded = %+v, want the second attempt's body", got)
	}
}

// The caller's context bounds the total, whatever the per-attempt timeout
// says. A handler that has already given up must not leave three attempts
// running behind it.
func TestCallerContextBoundsTheWholeCall(t *testing.T) {
	srv, cap := serve(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	})

	client := newClient(srv.URL, func(c *config.OutboundConfig) {
		c.Timeout = time.Second
		c.MaxAttempts = 5
	})

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	if err := client.JSON(ctx, http.MethodGet, "/x", nil, nil); err == nil {
		t.Fatal("JSON() error = nil, want the context deadline")
	}
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Errorf("elapsed = %v, want the call to stop at the caller's deadline", elapsed)
	}
	if got := cap.len(); got > 1 {
		t.Errorf("attempts = %d, want the retries abandoned once the caller gave up", got)
	}
}

// A context that is already dead must not produce a request at all. Retrying
// a cancelled call is work nobody is waiting for.
func TestCancelledContextIsNotRetried(t *testing.T) {
	srv, cap := serve(t, status)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := newClient(srv.URL).JSON(ctx, http.MethodGet, "/status/500", nil, nil); err == nil {
		t.Fatal("JSON() error = nil, want the cancellation")
	}
	if got := cap.len(); got != 0 {
		t.Errorf("attempts = %d, want 0", got)
	}
}

// Trap 3, and the cheapest of the six to get wrong. A response body that is
// closed without being drained does not return its connection to the pool:
// measured 4 connections for 4 undrained requests against 1 when they are
// drained. Retrying then exhausts the pool exactly when the downstream is
// already unhealthy.
func TestFailedAttemptsDoNotLeakConnections(t *testing.T) {
	var conns atomic.Int32

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write(bytes.Repeat([]byte("e"), 32<<10))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, nil)
	if err == nil {
		t.Fatal("JSON() error = nil, want an error")
	}

	if got := conns.Load(); got != 1 {
		t.Errorf("connections opened = %d, want 1 — the failed bodies were not drained", got)
	}
}

// The trap the design did not have: the per-attempt context cannot be
// cancelled when the retry loop returns a winning response, because the body
// has not been read yet. Measured against the stdlib — an 11-byte body
// survives the cancel because the transport already buffered it, a 1 MiB body
// stops after 3959 bytes with "context canceled".
//
// So a small fixture proves nothing here. This body is deliberately large
// enough that it cannot be buffered, and it arrives after a retry so the
// per-attempt context is genuinely in play.
func TestLargeResponseBodySurvivesTheRetryLoop(t *testing.T) {
	const size = 1 << 20

	blob := strings.Repeat("x", size)
	var n atomic.Int32
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"blob": blob})
	})

	var got struct {
		Blob string `json:"blob"`
	}
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, &got); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
	if len(got.Blob) != size {
		t.Errorf("decoded %d bytes, want %d — the per-attempt cancel truncated the body", len(got.Blob), size)
	}
}

// The body of the response that loses the last attempt is the only account of
// why the call failed, and it has to survive the retry loop. Every earlier
// attempt gets drained so its connection goes back to the pool — draining the
// final one too costs nothing visible until an incident, when ResponseError
// carries an empty Body and the log says a 500 happened and nothing else.
//
// Found by mutation: moving the loop's exit condition so the last attempt
// falls through the drain path leaves every other test in this package green.
func TestTheLastFailedAttemptKeepsItsBody(t *testing.T) {
	srv, cap := serve(t, status)

	err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)
	if cap.len() != 3 {
		t.Fatalf("attempts = %d, want 3", cap.len())
	}

	var respErr *ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("errors.As(*ResponseError) = false, err = %v", err)
	}
	if respErr.Body != failBody {
		t.Errorf("Body = %q, want %q — the last attempt's body was drained away", respErr.Body, failBody)
	}
}

// Retry-After is a number the downstream chooses, so it is a number an
// attacker or a misconfiguration chooses. Unbounded it is a way to pin this
// process: 99999 is a legal header value and parses to nearly 28 hours.
//
// Nothing else stops it. A Gin handler's request context carries no deadline —
// measured, ctx.Deadline() reports has=false — and HTTP_WRITE_TIMEOUT does not
// cancel it either, only sets a deadline on the connection write. A handler
// parked here stays parked, and the goroutines pile up while readiness stays
// green.
//
// Tested against the parser rather than through a live call, because the
// honest black-box version of this test would have to wait out the cap.
func TestRetryAfterIsCapped(t *testing.T) {
	tests := map[string]struct {
		header string
		want   time.Duration
	}{
		"absurd seconds":    {"99999", maxRetryAfter},
		"just over the cap": {"31", maxRetryAfter},
		"under the cap":     {"3", 3 * time.Second},
		"at the cap":        {"30", maxRetryAfter},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := retryAfter(tt.header)
			if !ok {
				t.Fatalf("retryAfter(%q) not accepted", tt.header)
			}
			if got != tt.want {
				t.Errorf("retryAfter(%q) = %v, want %v", tt.header, got, tt.want)
			}
			if got > maxRetryAfter {
				t.Errorf("retryAfter(%q) = %v, above the cap %v", tt.header, got, maxRetryAfter)
			}
		})
	}
}

// The HTTP-date form needs the same cap. It is the easier one to overlook:
// a date is not obviously a number, so a bound on the integer branch alone
// looks complete.
func TestRetryAfterCapsTheDateFormToo(t *testing.T) {
	far := time.Now().Add(24 * time.Hour).UTC().Format(http.TimeFormat)

	got, ok := retryAfter(far)
	if !ok {
		t.Fatalf("retryAfter(%q) not accepted", far)
	}
	if got > maxRetryAfter {
		t.Errorf("retryAfter(%q) = %v, above the cap %v", far, got, maxRetryAfter)
	}
}

// The success path has to drain too, and it is the easier one to forget: a
// caller that passes out == nil never touches the body, so nothing downstream
// of the client would notice the connection failing to come back.
//
// Same measurement as the failure case — undrained bodies cost one connection
// per request instead of one in total.
func TestSuccessfulResponsesDoNotLeakConnections(t *testing.T) {
	var conns atomic.Int32

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte("o"), 32<<10))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	client := newClient(srv.URL)
	for range 4 {
		if err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil); err != nil {
			t.Fatalf("JSON() error = %v, want nil", err)
		}
	}

	if got := conns.Load(); got != 1 {
		t.Errorf("connections opened = %d, want 1 — a discarded success body was not drained", got)
	}
}

// A single attempt is a legal configuration and has to mean no retry at all,
// not "one retry".
func TestMaxAttemptsOneDisablesRetry(t *testing.T) {
	srv, cap := serve(t, status)

	client := newClient(srv.URL, func(c *config.OutboundConfig) { c.MaxAttempts = 1 })
	err := client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)

	if !apperror.IsCode(err, apperror.CodeUnavailable) {
		t.Errorf("error = %v, want %s", err, apperror.CodeUnavailable)
	}
	if got := cap.len(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

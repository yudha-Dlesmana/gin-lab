package httpclient_test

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

	. "gin-boilerplate/internal/httpclient"
)

func failing(until int32, code int) func(http.ResponseWriter, *http.Request) {
	var n atomic.Int32

	return func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) <= until {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(failBody))

			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	}
}

func TestRetriesIdempotentMethodsUpToMaxAttempts(t *testing.T) {

	for _, method := range []string{
		http.MethodGet, http.MethodHead, http.MethodPut,
		http.MethodDelete, http.MethodOptions,
	} {
		t.Run(method, func(t *testing.T) {
			srv, capt := serve(t, status)

			err := newClient(srv.URL).JSON(t.Context(), method, "/status/500", nil, nil)
			if err == nil {
				t.Fatal("JSON() error = nil, want an error")
			}
			if got := capt.len(); got != 3 {
				t.Errorf("attempts = %d, want 3", got)
			}
		})
	}
}

func TestDoesNotRetryNonIdempotentMethods(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			srv, capt := serve(t, status)

			err := newClient(srv.URL).JSON(t.Context(), method, "/status/500", payload{ID: "abc"}, nil)
			if err == nil {
				t.Fatal("JSON() error = nil, want an error")
			}
			if got := capt.len(); got != 1 {
				t.Errorf("attempts = %d, want 1", got)
			}
		})
	}
}

func TestRetriesStopAtTheFirstSuccess(t *testing.T) {
	h := failing(1, http.StatusInternalServerError)
	srv, capt := serve(t, h)

	var got payload
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, &got); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
	if capt.len() != 2 {
		t.Errorf("attempts = %d, want 2", capt.len())
	}
	if got.ID != "abc" {
		t.Errorf("decoded = %+v, want the second attempt's body", got)
	}
}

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
			srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
				_, _ = w.Write([]byte(failBody))
			})

			_ = newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/x", nil, nil)

			if got := capt.len(); got != want {
				t.Errorf("attempts = %d, want %d", got, want)
			}
		})
	}
}

func TestRequestBodyIsReplayedOnEveryAttempt(t *testing.T) {
	h := failing(2, http.StatusInternalServerError)
	srv, capt := serve(t, h)

	in := payload{ID: "abc", Username: "yudha"}
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodPut, "/users/abc", in, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	calls := capt.all()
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

func TestHonoursRetryAfterInSeconds(t *testing.T) {
	var n atomic.Int32
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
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

	if capt.len() != 2 {
		t.Fatalf("attempts = %d, want 2", capt.len())
	}

	if elapsed < time.Second {
		t.Errorf("elapsed = %v, want >= 1s from Retry-After", elapsed)
	}
	if elapsed > 3*time.Second {
		t.Errorf("elapsed = %v, want the wait bounded near the header value", elapsed)
	}
}

func TestHonoursRetryAfterAsAnHTTPDate(t *testing.T) {
	var n atomic.Int32
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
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

	if capt.len() != 2 {
		t.Fatalf("attempts = %d, want 2", capt.len())
	}

	if elapsed < time.Second {
		t.Errorf("elapsed = %v, want the HTTP-date form honoured", elapsed)
	}
	if elapsed > 4*time.Second {
		t.Errorf("elapsed = %v, want the wait bounded near the header value", elapsed)
	}
}

func TestIgnoresUnusableRetryAfter(t *testing.T) {
	for _, header := range []string{"garbage", "-1", ""} {
		t.Run("header="+header, func(t *testing.T) {
			var n atomic.Int32
			srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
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

			if capt.len() != 2 {
				t.Fatalf("attempts = %d, want 2", capt.len())
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Errorf("elapsed = %v, want the backoff, not a parsed nonsense value", elapsed)
			}
		})
	}
}

func TestBackoffGrowsBetweenAttempts(t *testing.T) {
	srv, capt := serve(t, status)

	client := newClient(srv.URL, func(c *config.OutboundConfig) {
		c.RetryBaseDelay = 40 * time.Millisecond
	})
	_ = client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)

	calls := capt.all()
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

func TestBackoffIsJitteredWithinItsWindow(t *testing.T) {
	const backoff = 100 * time.Millisecond

	tr := NewRetryTransport(RetryTransportSpec{BaseDelay: backoff})

	seen := make(map[time.Duration]bool)
	for range 50 {
		d := tr.Delay(nil, 1)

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

func TestSlowAttemptDoesNotEatTheNextOne(t *testing.T) {
	var n atomic.Int32
	srv, capt := serve(t, func(w http.ResponseWriter, r *http.Request) {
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
	if capt.len() != 2 {
		t.Errorf("attempts = %d, want 2", capt.len())
	}
	if got.ID != "abc" {
		t.Errorf("decoded = %+v, want the second attempt's body", got)
	}
}

func TestCallerContextBoundsTheWholeCall(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, r *http.Request) {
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
	if got := capt.len(); got > 1 {
		t.Errorf("attempts = %d, want the retries abandoned once the caller gave up", got)
	}
}

func TestCancelledContextIsNotRetried(t *testing.T) {
	srv, capt := serve(t, status)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := newClient(srv.URL).JSON(ctx, http.MethodGet, "/status/500", nil, nil); err == nil {
		t.Fatal("JSON() error = nil, want the cancellation")
	}
	if got := capt.len(); got != 0 {
		t.Errorf("attempts = %d, want 0", got)
	}
}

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

func TestTheLastFailedAttemptKeepsItsBody(t *testing.T) {
	srv, capt := serve(t, status)

	err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)
	if capt.len() != 3 {
		t.Fatalf("attempts = %d, want 3", capt.len())
	}

	var respErr *ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("errors.As(*ResponseError) = false, err = %v", err)
	}
	if respErr.Body != failBody {
		t.Errorf("Body = %q, want %q — the last attempt's body was drained away", respErr.Body, failBody)
	}
}

func TestRetryAfterIsCapped(t *testing.T) {
	tests := map[string]struct {
		header string
		want   time.Duration
	}{
		"absurd seconds":    {"99999", MaxRetryAfter},
		"just over the cap": {"31", MaxRetryAfter},
		"under the cap":     {"3", 3 * time.Second},
		"at the cap":        {"30", MaxRetryAfter},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := RetryAfter(tt.header)
			if !ok {
				t.Fatalf("retryAfter(%q) not accepted", tt.header)
			}
			if got != tt.want {
				t.Errorf("retryAfter(%q) = %v, want %v", tt.header, got, tt.want)
			}
			if got > MaxRetryAfter {
				t.Errorf("retryAfter(%q) = %v, above the cap %v", tt.header, got, MaxRetryAfter)
			}
		})
	}
}

func TestRetryAfterCapsTheDateFormToo(t *testing.T) {
	far := time.Now().Add(24 * time.Hour).UTC().Format(http.TimeFormat)

	got, ok := RetryAfter(far)
	if !ok {
		t.Fatalf("retryAfter(%q) not accepted", far)
	}
	if got > MaxRetryAfter {
		t.Errorf("retryAfter(%q) = %v, above the cap %v", far, got, MaxRetryAfter)
	}
}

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

func TestMaxAttemptsOneDisablesRetry(t *testing.T) {
	srv, capt := serve(t, status)

	client := newClient(srv.URL, func(c *config.OutboundConfig) { c.MaxAttempts = 1 })
	err := client.JSON(t.Context(), http.MethodGet, "/status/500", nil, nil)

	if !apperror.IsCode(err, apperror.CodeUnavailable) {
		t.Errorf("error = %v, want %s", err, apperror.CodeUnavailable)
	}
	if got := capt.len(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

func TestRetryStopsWhenTheRemainingDeadlineCannotFitAnotherAttempt(t *testing.T) {
	srv, capt := serve(t, status)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	err := newClient(srv.URL).JSON(ctx, http.MethodGet, "/status/500", nil, nil)
	if err == nil {
		t.Fatal("JSON() error = nil, want an error")
	}
	if got := capt.len(); got != 1 {
		t.Errorf("attempts = %d, want 1: one attempt plus a 2s per-attempt timeout does not fit in "+
			"a 1s deadline, so the second attempt can only burn the caller's remaining time", got)
	}

	var respErr *ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("error = %v (%T), want *ResponseError. Stopping early is only worth doing if the "+
			"downstream failure survives it — a bare context deadline says nothing", err, err)
	}
	if respErr.Status != http.StatusInternalServerError {
		t.Errorf("Status = %d, want %d", respErr.Status, http.StatusInternalServerError)
	}
	if respErr.Body != failBody {
		t.Errorf("Body = %q, want %q: the budget check has to run before the body is drained", respErr.Body, failBody)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Error("error is DeadlineExceeded: the call gave up on its own terms, so it must not be " +
			"reported as the caller running out of time")
	}
}

func TestARetryAfterLargerThanTheBudgetIsNotSleptOn(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(failBody))
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	err := newClient(srv.URL).JSON(ctx, http.MethodGet, "/x", nil, nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("JSON() error = nil, want an error")
	}
	if got := capt.len(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
	if elapsed >= time.Second {
		t.Errorf("elapsed = %v, want well under the 1s deadline: the 30s Retry-After was honoured "+
			"until the caller's context cut it off, which is the whole budget spent on one header", elapsed)
	}

	var respErr *ResponseError
	if !errors.As(err, &respErr) || respErr.Status != http.StatusServiceUnavailable {
		t.Errorf("error = %v, want a *ResponseError carrying 503", err)
	}
}

func TestRetryIgnoresTheBudgetWhenTheCallerHasNoDeadline(t *testing.T) {
	srv, capt := serve(t, status)

	if err := newClient(srv.URL).JSON(context.Background(), http.MethodGet, "/status/500", nil, nil); err == nil {
		t.Fatal("JSON() error = nil, want an error")
	}
	if got := capt.len(); got != 3 {
		t.Errorf("attempts = %d, want 3: a context with no deadline has no budget to run out of, "+
			"and a background job must keep the retries it was configured for", got)
	}
}

func TestRetryStillRunsEveryAttemptWhenTheDeadlineHasRoom(t *testing.T) {
	srv, capt := serve(t, status)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	client := newClient(srv.URL, func(c *config.OutboundConfig) { c.Timeout = 500 * time.Millisecond })

	if err := client.JSON(ctx, http.MethodGet, "/status/500", nil, nil); err == nil {
		t.Fatal("JSON() error = nil, want an error")
	}
	if got := capt.len(); got != 3 {
		t.Errorf("attempts = %d, want 3: 3s of headroom fits two more 500ms attempts, so the budget "+
			"check must not be reading the comparison backwards", got)
	}
}

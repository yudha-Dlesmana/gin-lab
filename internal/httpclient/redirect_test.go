package httpclient

import (
	"errors"
	"net/http"
	"testing"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
)

// redirectTo starts a downstream that always redirects to target, plus the
// capture for whatever sits at the other end.
func redirectTo(t *testing.T, code int) (from string, fromCap, toCap *capture) {
	t.Helper()

	to, toCap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	})
	src, fromCap := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, to.URL+"/elsewhere", code)
	})

	return src.URL, fromCap, toCap
}

// The client refuses to follow redirects, and everything else about this
// package depends on that.
//
// Following them costs three things, all measured: each hop runs its own retry
// loop (a flaky host redirecting to a dead one produced six wire requests for
// one call), the second host's failures land on this Client's breaker so a
// healthy first host stops being reachable, and per-attempt timeouts multiply
// by the number of hops.
//
// Refusing turns all of that into one loud 302 that names the URL we asked
// for, which is what a misconfigured base URL should look like.
func TestRedirectIsNotFollowed(t *testing.T) {
	base, fromCap, toCap := redirectTo(t, http.StatusFound)

	var got payload
	err := newClient(base).JSON(t.Context(), http.MethodGet, "/somewhere", nil, &got)
	if err == nil {
		t.Fatal("JSON() error = nil, want the redirect reported")
	}

	if fromCap.len() != 1 {
		t.Errorf("requests to the redirecting host = %d, want 1", fromCap.len())
	}
	if toCap.len() != 0 {
		t.Errorf("requests to the redirect target = %d, want 0", toCap.len())
	}
	if got != (payload{}) {
		t.Errorf("decoded = %+v, want nothing decoded", got)
	}
}

// A redirect is our configuration being wrong, not the downstream being down.
// Mapping it to Unavailable would tell our own caller to try again, and the
// retry would ask the same wrong URL forever.
func TestRedirectIsOurFaultNotTheirs(t *testing.T) {
	base, _, _ := redirectTo(t, http.StatusFound)

	err := newClient(base).JSON(t.Context(), http.MethodGet, "/somewhere", nil, nil)

	if !apperror.IsCode(err, apperror.CodeInternal) {
		t.Errorf("code = %v, want %s", err, apperror.CodeInternal)
	}

	var respErr *ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("errors.As(*ResponseError) = false, err = %v", err)
	}
	if respErr.Status != http.StatusFound {
		t.Errorf("Status = %d, want 302", respErr.Status)
	}
	// The URL we asked for, not the one we were pointed at — that is the one
	// whoever reads this line has to go and fix.
	if respErr.URL != base+"/somewhere" {
		t.Errorf("URL = %q, want %q", respErr.URL, base+"/somewhere")
	}
}

// Every redirect status, not just the one http.Redirect happens to default to.
// 307 and 308 are the ones that would replay the request body if followed.
func TestEveryRedirectStatusStopsAtTheFirstHop(t *testing.T) {
	for _, code := range []int{
		http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect,
	} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			base, fromCap, toCap := redirectTo(t, code)

			err := newClient(base).JSON(t.Context(), http.MethodGet, "/somewhere", nil, nil)

			if fromCap.len() != 1 {
				t.Errorf("requests to the redirecting host = %d, want 1", fromCap.len())
			}
			if toCap.len() != 0 {
				t.Errorf("requests to the redirect target = %d, want 0", toCap.len())
			}

			var respErr *ResponseError
			if !errors.As(err, &respErr) {
				t.Fatalf("errors.As(*ResponseError) = false, err = %v", err)
			}
			if respErr.Status != code {
				t.Errorf("Status = %d, want %d", respErr.Status, code)
			}
		})
	}
}

// A downstream stuck on a redirect loop must not take the circuit down with
// it. The host is answering, quickly and correctly — we are asking the wrong
// question, and opening the circuit would hide that behind an outage that
// looks like theirs.
func TestRedirectsDoNotOpenTheBreaker(t *testing.T) {
	base, fromCap, _ := redirectTo(t, http.StatusFound)

	client := newClient(base, oneAttempt, func(c *config.OutboundConfig) {
		c.BreakerFailures = 2
	})

	for range 5 {
		_ = client.JSON(t.Context(), http.MethodGet, "/somewhere", nil, nil)
	}

	if got := fromCap.len(); got != 5 {
		t.Errorf("requests reaching the server = %d, want all 5", got)
	}
}

// Nor may they be retried: the same wrong URL produces the same 302 three
// times, at three times the load.
func TestRedirectsAreNotRetried(t *testing.T) {
	base, fromCap, _ := redirectTo(t, http.StatusFound)

	_ = newClient(base).JSON(t.Context(), http.MethodGet, "/somewhere", nil, nil)

	if got := fromCap.len(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

package httpclient_test

import (
	"errors"
	"net/http"
	"testing"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"

	. "gin-boilerplate/internal/httpclient"
)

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

	if respErr.URL != base+"/somewhere" {
		t.Errorf("URL = %q, want %q", respErr.URL, base+"/somewhere")
	}
}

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

func TestRedirectsAreNotRetried(t *testing.T) {
	base, fromCap, _ := redirectTo(t, http.StatusFound)

	_ = newClient(base).JSON(t.Context(), http.MethodGet, "/somewhere", nil, nil)

	if got := fromCap.len(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}

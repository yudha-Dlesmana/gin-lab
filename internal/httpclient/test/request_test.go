package httpclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"

	. "gin-boilerplate/internal/httpclient"
)

func codeOf(t *testing.T, err error) apperror.Code {
	t.Helper()

	if err == nil {
		t.Fatal("err = nil, want an error")
	}

	var appErr *apperror.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %T, want *apperror.Error", err)
	}

	return appErr.Code
}

func TestACallerThatHangsUpIsNotAnOutage(t *testing.T) {
	srv, _ := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	client := newClient(srv.URL, func(c *config.OutboundConfig) {
		c.MaxAttempts = 1
	})

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	err := client.JSON(ctx, http.MethodGet, "/hang", nil, nil)

	if got := codeOf(t, err); got != apperror.CodeCanceled {
		t.Errorf("code = %q, want %q", got, apperror.CodeCanceled)
	}

	var appErr *apperror.Error
	errors.As(err, &appErr)
	if appErr.HTTPStatus() >= http.StatusInternalServerError {
		t.Errorf("status = %d, want below 500 so response.Error logs no error",
			appErr.HTTPStatus())
	}
	if !errors.Is(err, context.Canceled) {
		t.Error("the cause was dropped, so the log line cannot say why the call ended")
	}
}

func TestOurOwnTimeoutIsStillAnOutage(t *testing.T) {
	srv, _ := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	client := newClient(srv.URL, func(c *config.OutboundConfig) {
		c.MaxAttempts = 1
		c.Timeout = 40 * time.Millisecond
	})

	err := client.JSON(t.Context(), http.MethodGet, "/hang", nil, nil)

	if got := codeOf(t, err); got != apperror.CodeUnavailable {
		t.Errorf("code = %q, want %q: the caller was still waiting, so this is the "+
			"peer's failure, not a cancellation", got, apperror.CodeUnavailable)
	}
}

func TestTheHandlersOwnDeadlineIsAGatewayTimeout(t *testing.T) {
	srv, _ := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	client := newClient(srv.URL, func(c *config.OutboundConfig) {
		c.MaxAttempts = 1
	})

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()

	err := client.JSON(ctx, http.MethodGet, "/hang", nil, nil)

	if got := codeOf(t, err); got != apperror.CodeDeadlineExceeded {
		t.Errorf("code = %q, want %q: our own deadline is not the caller hanging up",
			got, apperror.CodeDeadlineExceeded)
	}

	var appErr *apperror.Error
	errors.As(err, &appErr)
	if appErr.HTTPStatus() != http.StatusGatewayTimeout {
		t.Errorf("status = %d, want %d", appErr.HTTPStatus(), http.StatusGatewayTimeout)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Error("the cause was dropped, so the log line cannot say why the call ended")
	}
}

func TestAnOversizeResponseIsRejectedRatherThanTruncated(t *testing.T) {
	huge := `{"id":"` + strings.Repeat("a", MaxResponseBytes) + `"}`

	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(huge))
	})

	var out payload
	err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/big", nil, &out)

	if got := codeOf(t, err); got != apperror.CodeInternal {
		t.Errorf("code = %q, want %q", got, apperror.CodeInternal)
	}
	if out.ID != "" {
		t.Errorf("len(ID) = %d, want 0: a rejected body must not leave half a value "+
			"behind", len(out.ID))
	}
}

func TestQueryReachesThePeerAsAQuery(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	_, err := newClient(srv.URL).Do(t.Context(), Request{
		Method: http.MethodGet,
		Path:   "/examples",
		Query:  url.Values{"page": {"2"}, "size": {"50"}},
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	got := capt.all()[0]
	if got.path != "/examples" {
		t.Errorf("path = %q, want %q: the query leaked into the path", got.path, "/examples")
	}
	if got.query != "page=2&size=50" {
		t.Errorf("query = %q, want %q", got.query, "page=2&size=50")
	}
}

func TestCallerHeadersReachThePeer(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	_, err := newClient(srv.URL).Do(t.Context(), Request{
		Method: http.MethodGet,
		Path:   "/x",
		Header: http.Header{
			"Authorization":   {"Bearer token"},
			"Idempotency-Key": {"abc"},
		},
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	sent := capt.all()[0].header
	if got := sent.Get("Authorization"); got != "Bearer token" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer token")
	}
	if got := sent.Get("Idempotency-Key"); got != "abc" {
		t.Errorf("Idempotency-Key = %q, want %q", got, "abc")
	}
}

func TestTheClientKeepsItsOwnContentNegotiation(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	_, err := newClient(srv.URL).Do(t.Context(), Request{
		Method: http.MethodPost,
		Path:   "/x",
		Body:   payload{ID: "abc"},
		Header: http.Header{
			"Accept":       {"text/plain"},
			"Content-Type": {"application/xml"},
		},
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	sent := capt.all()[0].header
	for _, h := range []string{"Accept", "Content-Type"} {
		got := sent.Values(h)
		if len(got) != 1 || got[0] != "application/json" {
			t.Errorf("%s = %q, want exactly [application/json]", h, got)
		}
	}
}

func TestDoReturnsTheStatusAndHeadersJSONHides(t *testing.T) {
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/examples/abc")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"abc","username":"yudha"}`))
	})

	var out payload
	res, err := newClient(srv.URL).Do(t.Context(), Request{
		Method: http.MethodPost,
		Path:   "/examples",
		Body:   payload{Username: "yudha"},
		Out:    &out,
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	if res.Status != http.StatusCreated {
		t.Errorf("Status = %d, want %d", res.Status, http.StatusCreated)
	}
	if got := res.Header.Get("Location"); got != "/examples/abc" {
		t.Errorf("Location = %q, want %q", got, "/examples/abc")
	}
	if got := res.Header.Get("ETag"); got != `"v1"` {
		t.Errorf("ETag = %q, want %q", got, `"v1"`)
	}
	if out.ID != "abc" {
		t.Errorf("ID = %q, want %q: Do must still decode", out.ID, "abc")
	}
}

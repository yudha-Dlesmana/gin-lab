package httpclient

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

// A caller that hangs up is not a peer that broke. Reporting it as UNAVAILABLE
// costs twice: response.Error writes an ERROR line for every dropped connection,
// and the 5xx it returns is written to a socket that is already gone. On a
// mobile client that is one false alarm per lost signal.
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

// The other half of the same decision. Our own per-attempt deadline expiring is
// the peer being too slow, which is exactly what UNAVAILABLE means — and it
// cancels a context too. Only the *caller's* context separates the two, which is
// why mapTransportError takes ctx rather than matching on the error's sentinel.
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

// The third case, and the one the handler timeout created. A deadline on the
// caller's context is this service running out of time, not the caller walking
// away and not the peer being slow — so it is neither 499 nor 503. Answering
// 499 would file every handler timeout under "mobile client lost signal", which
// is the exact misreading the 499 mapping was written to end, and it stays
// below 500 so nothing ever logs an error for it.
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

// Without a limit the decoder follows the peer wherever it goes: a broken
// service, or a proxy answering with an unbounded error page, becomes this
// service's out-of-memory. Measured before the limit existed — a 64 MiB body
// decoded whole, with err nil.
//
// The failure has to be loud. LimitReader cutting a JSON document mid-value
// leaves the decoder at "unexpected EOF", so an oversize body is an error rather
// than a struct filled in halfway.
func TestAnOversizeResponseIsRejectedRatherThanTruncated(t *testing.T) {
	huge := `{"id":"` + strings.Repeat("a", maxResponseBytes) + `"}`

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

// url.JoinPath escapes "?" into %3F, so a query written into Path arrives as a
// literal path segment and the peer sees a 404 for a request that looked right
// in the source. Query is a separate field for that reason, not for tidiness.
func TestQueryReachesThePeerAsAQuery(t *testing.T) {
	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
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

	got := cap.all()[0]
	if got.path != "/examples" {
		t.Errorf("path = %q, want %q: the query leaked into the path", got.path, "/examples")
	}
	if got.query != "page=2&size=50" {
		t.Errorf("query = %q, want %q", got.query, "page=2&size=50")
	}
}

// Headers are the reason a real peer can be called at all — an Authorization
// this package knows nothing about, an Idempotency-Key the caller owns. Add
// rather than Set, so a caller sending two of something keeps both.
func TestCallerHeadersReachThePeer(t *testing.T) {
	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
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

	sent := cap.all()[0].header
	if got := sent.Get("Authorization"); got != "Bearer token" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer token")
	}
	if got := sent.Get("Idempotency-Key"); got != "abc" {
		t.Errorf("Idempotency-Key = %q, want %q", got, "abc")
	}
}

// The two headers the client owns are set after the caller's are copied, so they
// cannot be overridden by accident. This client only ever speaks JSON; a caller
// that talks it into asking for text/plain gets a decode failure it did not ask
// for, from a line it never wrote.
func TestTheClientKeepsItsOwnContentNegotiation(t *testing.T) {
	srv, cap := serve(t, func(w http.ResponseWriter, _ *http.Request) {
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

	// Values, not Get. Set-then-Add leaves both values on the header and Get
	// returns only the first, so asserting Get would pass while the peer receives
	// "application/json, text/plain" and picks whichever it likes
	sent := cap.all()[0].header
	for _, h := range []string{"Accept", "Content-Type"} {
		got := sent.Values(h)
		if len(got) != 1 || got[0] != "application/json" {
			t.Errorf("%s = %q, want exactly [application/json]", h, got)
		}
	}
}

// What JSON throws away. A 201 says where the thing was created and an ETag says
// what to send back on the next write; neither survives a signature that returns
// only an error.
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

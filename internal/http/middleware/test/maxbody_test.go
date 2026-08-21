package middleware_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "gin-boilerplate/internal/http/middleware"
)

const testLimit = 32

type bodyWire struct {
	status int
	closed bool
	read   int64
	err    error
}

func draining(out *bodyWire) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		out.read, out.err = n, err

		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)

			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

func unsized(s string) io.Reader {
	return struct{ io.Reader }{strings.NewReader(s)}
}

func postWithLimit(t *testing.T, wrap func(http.Handler) http.Handler, body io.Reader) bodyWire {
	t.Helper()

	out := &bodyWire{}
	srv := httptest.NewServer(wrap(draining(out)))
	t.Cleanup(srv.Close)

	req, err := http.NewRequest(http.MethodPost, srv.URL, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("no response: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	if _, err := io.ReadAll(res.Body); err != nil {
		t.Fatalf("read response body: %v", err)
	}

	out.status = res.StatusCode
	out.closed = res.Close

	return *out
}

func limited(h http.Handler) http.Handler { return MaxBody(h, testLimit) }

func TestMaxBodyStopsTheReadAtTheLimit(t *testing.T) {
	got := postWithLimit(t, limited, strings.NewReader(strings.Repeat("a", testLimit+1)))

	var tooLarge *http.MaxBytesError
	if !errors.As(got.err, &tooLarge) {
		t.Fatalf("handler read err = %v, want *http.MaxBytesError: the body was never wrapped",
			got.err)
	}
	if tooLarge.Limit != testLimit {
		t.Errorf("MaxBytesError.Limit = %d, want %d: the limit reported to the client is not "+
			"the one configured", tooLarge.Limit, testLimit)
	}
	if got.read != testLimit {
		t.Errorf("handler received %d bytes before the error, want %d", got.read, testLimit)
	}
}

func TestMaxBodyAcceptsExactlyTheLimit(t *testing.T) {
	got := postWithLimit(t, limited, strings.NewReader(strings.Repeat("a", testLimit)))

	if got.err != nil {
		t.Fatalf("a body of exactly %d bytes failed with %v: the bound is off by one and every "+
			"client sitting on the documented limit is rejected", testLimit, got.err)
	}
	if got.read != testLimit {
		t.Errorf("handler received %d bytes, want %d", got.read, testLimit)
	}
	if got.status != http.StatusOK {
		t.Errorf("status = %d, want %d", got.status, http.StatusOK)
	}
}

func TestMaxBodyCountsBytesNotTheDeclaredLength(t *testing.T) {
	got := postWithLimit(t, limited, unsized(strings.Repeat("a", testLimit+1)))

	var tooLarge *http.MaxBytesError
	if !errors.As(got.err, &tooLarge) {
		t.Fatalf("a chunked body of %d bytes passed with err = %v: the limit only holds when "+
			"the client declares Content-Length, which an attacker chooses not to do",
			testLimit+1, got.err)
	}
}

func TestMaxBodyLeavesTheStatusToTheHandler(t *testing.T) {
	got := postWithLimit(t, limited, strings.NewReader(strings.Repeat("a", testLimit+1)))

	if got.status != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want %d: MaxBody answered on its own instead of letting the "+
			"handler map the error through apperror", got.status, http.StatusRequestEntityTooLarge)
	}
}

func TestMaxBodyMarksTheConnectionSoTheRestIsNotDrained(t *testing.T) {
	got := postWithLimit(t, limited, strings.NewReader(strings.Repeat("a", testLimit+1)))

	if !got.closed {
		t.Error("the response did not ask to close the connection: MaxBytesReader reaches the " +
			"server only through a type assertion on the concrete *http.response, so a wrapped " +
			"ResponseWriter silently loses it and the server goes on reading the oversize body")
	}
}

func TestMaxBodyOutsideTimeoutKeepsTheServerHint(t *testing.T) {
	inside := func(h http.Handler) http.Handler {
		return Timeout(MaxBody(h, testLimit), testTimeout)
	}

	got := postWithLimit(t, inside, strings.NewReader(strings.Repeat("a", testLimit+1)))

	if got.closed {
		t.Skip("wrapping no longer hides requestTooLarge: the ordering guard above is now free")
	}
	if !errors.As(got.err, new(*http.MaxBytesError)) {
		t.Fatalf("read err = %v, want the limit to still apply when wrapped", got.err)
	}
}

func TestMaxBodyPassesThroughARequestWithNoBody(t *testing.T) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		if r.Body != nil {
			t.Error("MaxBody invented a Body where the caller passed none")
		}
		w.WriteHeader(http.StatusOK)
	})

	req, err := http.NewRequest(http.MethodGet, "/", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	rec := httptest.NewRecorder()
	MaxBody(next, testLimit).ServeHTTP(rec, req)

	if !reached {
		t.Fatal("the next handler never ran: a nil Body panicked inside MaxBody")
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

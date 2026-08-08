package middleware

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/reqctx"
)

const (
	testTimeout = 200 * time.Millisecond
	testHold    = 600 * time.Millisecond
)

// wire is the client's view of a response, kept as values rather than an
// *http.Response so the body is read and closed in exactly one place.
type wire struct {
	status  int
	header  http.Header
	body    string
	elapsed time.Duration
}

// served runs h behind Timeout against a real listener.
//
// A real server rather than httptest.NewRecorder, because half of what is being
// asserted only exists on the wire: net/http sniffs the Content-Type of a body
// nobody declared, and a response that is written but not delivered looks
// identical to a recorder.
func served(t *testing.T, h http.Handler, req func(string) *http.Request) wire {
	t.Helper()

	srv := httptest.NewServer(Timeout(h, testTimeout))
	t.Cleanup(srv.Close)

	// The client's own deadline is not belt and braces. Take the wrapper away
	// and the request context never gets a deadline at all, so a handler waiting
	// on Done waits for a client that is waiting for it: without this the
	// failure is a hung test that ends at the package timeout rather than a
	// message naming the cause.
	client := &http.Client{Timeout: testTimeout + testHold}

	start := time.Now()
	res, err := client.Do(req(srv.URL))
	if err != nil {
		t.Fatalf("no response within %v: nothing bounded the handler (%v)", client.Timeout, err)
	}
	elapsed := time.Since(start)

	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return wire{status: res.StatusCode, header: res.Header, body: string(body), elapsed: elapsed}
}

func get(url string) *http.Request {
	req, _ := http.NewRequest(http.MethodGet, url, nil)

	return req
}

// overrunning keeps working after its deadline fires, which is the only handler
// shape that can tell a bounded request apart from one that merely reports a
// timeout once the work happens to finish.
func overrunning() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		time.Sleep(testHold)
		w.WriteHeader(http.StatusOK)
	}
}

func TestOverrunAnswers504AsJSONWhenTheDeadlineFires(t *testing.T) {
	got := served(t, overrunning(), get)

	if got.status != http.StatusGatewayTimeout {
		t.Errorf("status = %d, want %d: http.TimeoutHandler writes 503 on its own, and the "+
			"apperror mapping calls this 504", got.status, http.StatusGatewayTimeout)
	}
	// Not a nicety. The response is delivered when the deadline fires, not when
	// the handler finally returns, and only a duration can tell the two apart.
	if got.elapsed > testTimeout+testHold/2 {
		t.Errorf("client waited %v for a %v deadline: the response is delivered when the "+
			"handler finishes", got.elapsed.Round(time.Millisecond), testTimeout)
	}
	if ct := got.header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json: net/http sniffed a body it was "+
			"never told the type of", ct)
	}
	if !strings.Contains(got.body, string(apperror.CodeDeadlineExceeded)) {
		t.Errorf("body = %s, want the error envelope carrying %s",
			got.body, apperror.CodeDeadlineExceeded)
	}
}

// The deadline is the whole reason this wrapper exists: without it a Gin
// request context reports Deadline() has=false and nothing downstream — not the
// httpclient, not gorm, not redis — can ever stop early.
func TestTheHandlerContextCarriesTheDeadline(t *testing.T) {
	type observed struct {
		set       bool
		remaining time.Duration
		err       error
	}
	seen := make(chan observed, 1)

	h := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		deadline, ok := r.Context().Deadline()
		<-r.Context().Done()
		seen <- observed{set: ok, remaining: time.Until(deadline), err: r.Context().Err()}
	})

	served(t, h, get)

	o := <-seen
	if !o.set {
		t.Fatal("the handler context has no deadline: nothing downstream can stop early")
	}
	if o.remaining > 0 {
		t.Errorf("deadline still %v away when Done fired", o.remaining)
	}
	if !errors.Is(o.err, context.DeadlineExceeded) {
		t.Errorf("ctx.Err() = %v, want %v", o.err, context.DeadlineExceeded)
	}
}

// A dependency being down is a 503 the handler means, and it has to survive.
// The fired deadline is the only thing separating it from the 503 that
// http.TimeoutHandler writes for itself, which is why the writer checks the
// context rather than the status alone.
func TestAHandlersOwn503IsNotRewritten(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"UNAVAILABLE"}}`))
	})

	got := served(t, h, get)

	if got.status != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d: a 503 the handler wrote itself was rewritten as a timeout",
			got.status, http.StatusServiceUnavailable)
	}
	if !strings.Contains(got.body, "UNAVAILABLE") {
		t.Errorf("body = %s, want the handler's own envelope", got.body)
	}
}

// Everything a handler that finished in time wrote has to pass through
// untouched. The wrapper only owns the response it produces itself.
func TestAFastHandlerPassesThrough(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Handler", "ran")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":"ok"}`))
	})

	got := served(t, h, get)

	if got.status != http.StatusCreated {
		t.Errorf("status = %d, want %d", got.status, http.StatusCreated)
	}
	if h := got.header.Get("X-Handler"); h != "ran" {
		t.Errorf("X-Handler = %q, want the handler's own header to survive", h)
	}
	if got.body != `{"data":"ok"}` {
		t.Errorf("body = %s, want the handler's own body", got.body)
	}
}

// The id is minted out here rather than left to RequestID, and the timeout path
// is the reason: an id set inside the engine lives on the buffered writer, and
// the branch that writes a timeout never copies those headers back. Asserting
// it on a fast response would pass either way.
func TestTheTimeoutResponseCarriesARequestID(t *testing.T) {
	got := served(t, overrunning(), get)

	if got.header.Get(HeaderRequestID) == "" {
		t.Error("no X-Request-Id on the timeout response: nothing can correlate it to a log line")
	}
}

// An inbound id has to be reused, not replaced. Minting a second one out here
// would leave the caller's id on the request and a different one on the
// response header — two names for one call, and the log line agreeing with
// neither.
func TestAnInboundRequestIDIsReused(t *testing.T) {
	const id = "caller-supplied-id"

	seen := make(chan string, 1)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get(HeaderRequestID)
		w.WriteHeader(http.StatusOK)
	})

	got := served(t, h, func(url string) *http.Request {
		req := get(url)
		req.Header.Set(HeaderRequestID, id)

		return req
	})

	if echoed := got.header.Get(HeaderRequestID); echoed != id {
		t.Errorf("response X-Request-Id = %q, want the caller's %q", echoed, id)
	}
	if inHandler := <-seen; inHandler != id {
		t.Errorf("handler saw X-Request-Id = %q, want %q", inHandler, id)
	}
}

// The wrapper echoes the id straight onto the response, so it has to run the
// same sanitising RequestID does — an unchecked one is whatever the caller
// decided to put on our response, and it reaches every log pipeline that reads
// the header. Anything worse than this, a CRLF for instance, never gets the
// chance: net/http refuses to send it.
func TestAMalformedInboundRequestIDIsReplaced(t *testing.T) {
	const bad = "not a valid id"

	got := served(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), func(url string) *http.Request {
		req := get(url)
		req.Header.Set(HeaderRequestID, bad)

		return req
	})

	echoed := got.header.Get(HeaderRequestID)
	if echoed == "" {
		t.Fatal("no X-Request-Id at all: a malformed one has to be replaced, not dropped")
	}
	if echoed == bad {
		t.Errorf("X-Request-Id = %q: the caller's malformed id was echoed back unchecked", echoed)
	}
}

// reqctx.TimedOut is what Logger and Metrics read to report 504 for a response
// they never see. Both hand it the request's context; handing it a *gin.Context
// compiles and is always false, because gin.Context.Err() returns nil unless
// engine.ContextWithFallback is set.
func TestTimedOutReadsTheDeadlineNotTheCancellation(t *testing.T) {
	expired, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-expired.Done()

	canceled, cancelIt := context.WithCancel(context.Background())
	cancelIt()

	if !reqctx.TimedOut(expired) {
		t.Error("an expired deadline reads as not timed out")
	}
	if reqctx.TimedOut(canceled) {
		t.Error("a caller hanging up reads as a timeout: that is a 499, not a 504")
	}
	if reqctx.TimedOut(context.Background()) {
		t.Error("a live context reads as timed out")
	}
}

package middleware_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/reqctx"
	"gin-boilerplate/internal/http/response"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/http/middleware"
)

const (
	testTimeout = 200 * time.Millisecond
	testHold    = 600 * time.Millisecond
)

type wire struct {
	status  int
	header  http.Header
	body    string
	elapsed time.Duration
}

func served(t *testing.T, h http.Handler, req func(string) *http.Request) wire {
	t.Helper()

	srv := httptest.NewServer(Timeout(h, testTimeout))
	t.Cleanup(srv.Close)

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

func TestTheTimeoutResponseCarriesARequestID(t *testing.T) {
	got := served(t, overrunning(), get)

	if got.header.Get(HeaderRequestID) == "" {
		t.Error("no X-Request-Id on the timeout response: nothing can correlate it to a log line")
	}
}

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

func TestALateHandlerStillLogsWhatFailedAfterThe504(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := useCapture(t)

	const cause = "GET http://downstream/orders: 503: downstream exploded"

	logged := make(chan struct{})
	engine := gin.New()
	engine.GET("/", func(c *gin.Context) {
		<-c.Request.Context().Done()
		response.Error(c, apperror.Unavailable("upstream service is unavailable", errors.New(cause)))
		close(logged)
	})

	w := served(t, engine, get)
	<-logged

	if w.status != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want %d", w.status, http.StatusGatewayTimeout)
	}
	if strings.Contains(w.body, cause) {
		t.Errorf("body = %q, want the generic timeout envelope: the writer is already spent when a "+
			"late handler answers, so nothing it says can reach the client", w.body)
	}

	if len(logs.records) != 1 {
		t.Fatalf("records = %d, want 1. A handler that answers after TimeoutHandler has written the "+
			"504 still runs response.Error, and that one line is the only place the real cause "+
			"survives — the response cannot carry it", len(logs.records))
	}

	rec := logs.records[0]
	if rec.Level != slog.LevelError {
		t.Errorf("level = %v, want %v", rec.Level, slog.LevelError)
	}
	if rec.Message != "request failed" {
		t.Errorf("message = %q, want %q", rec.Message, "request failed")
	}

	attrs := attrsOf(rec)
	if got := attrs["code"]; got != string(apperror.CodeUnavailable) {
		t.Errorf("code = %q, want %q: the 504 on the wire says DEADLINE_EXCEEDED, so the log is what "+
			"tells an operator the deadline was spent waiting on a downstream", got, apperror.CodeUnavailable)
	}
	if !strings.Contains(attrs["error"], cause) {
		t.Errorf("error = %q, want it to carry %q", attrs["error"], cause)
	}
}

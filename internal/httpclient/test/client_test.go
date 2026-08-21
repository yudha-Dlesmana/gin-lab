package httpclient_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"

	. "gin-boilerplate/internal/httpclient"
)

const failBody = "downstream exploded"

func baseConfig() config.OutboundConfig {
	return config.OutboundConfig{
		Timeout:         2 * time.Second,
		MaxAttempts:     3,
		RetryBaseDelay:  time.Millisecond,
		BreakerFailures: 1000,
		BreakerReset:    time.Minute,
	}
}

func newClient(baseURL string, tune ...func(*config.OutboundConfig)) *Client {
	cfg := baseConfig()
	for _, f := range tune {
		f(&cfg)
	}

	return New(cfg, baseURL)
}

type call struct {
	method string
	path   string
	query  string
	header http.Header
	body   string
	at     time.Time
}

type capture struct {
	mu    sync.Mutex
	calls []call
}

func (c *capture) record(r *http.Request) {
	body := readAll(r)

	c.mu.Lock()
	defer c.mu.Unlock()

	c.calls = append(c.calls, call{
		method: r.Method,
		path:   r.URL.Path,
		query:  r.URL.RawQuery,
		header: r.Header.Clone(),
		body:   body,
		at:     time.Now(),
	})
}

func (c *capture) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.calls)
}

func (c *capture) all() []call {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]call(nil), c.calls...)
}

func readAll(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	b, _ := io.ReadAll(r.Body)

	return string(b)
}

func serve(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *capture) {
	t.Helper()

	capt := new(capture)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capt.record(r)
		h(w, r)
	}))
	t.Cleanup(srv.Close)

	return srv, capt
}

func status(w http.ResponseWriter, r *http.Request) {
	code, err := strconv.Atoi(path.Base(r.URL.Path))
	if err != nil {
		code = http.StatusOK
	}
	w.WriteHeader(code)
	_, _ = w.Write([]byte(failBody))
}

type payload struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

func TestJSONDecodesASuccessfulResponse(t *testing.T) {
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"abc","username":"yudha"}`))
	})

	var got payload
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/users/abc", nil, &got); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	if got.ID != "abc" || got.Username != "yudha" {
		t.Errorf("decoded = %+v, want {abc yudha}", got)
	}
}

func TestJSONEncodesTheRequestBody(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})

	in := payload{ID: "abc", Username: "yudha"}
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodPost, "/users", in, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	calls := capt.all()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if got := calls[0].body; got != `{"id":"abc","username":"yudha"}` {
		t.Errorf("body = %s, want the marshalled payload", got)
	}
	if got := calls[0].header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
}

func TestJSONWithNilInputSendsNoBody(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	if err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/users", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}

	calls := capt.all()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if calls[0].body != "" {
		t.Errorf("body = %q, want empty", calls[0].body)
	}
	if _, ok := calls[0].header["Content-Type"]; ok {
		t.Errorf("Content-Type set on a request with no body")
	}
}

func TestJSONWithNilOutputIgnoresTheBody(t *testing.T) {
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	})

	if err := newClient(srv.URL).JSON(t.Context(), http.MethodDelete, "/users/abc", nil, nil); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
}

func TestJSONAcceptsANoContentResponse(t *testing.T) {
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	var got payload
	if err := newClient(srv.URL).JSON(t.Context(), http.MethodDelete, "/users/abc", nil, &got); err != nil {
		t.Fatalf("JSON() error = %v, want nil", err)
	}
	if got != (payload{}) {
		t.Errorf("decoded = %+v, want the zero value", got)
	}
}

func TestJSONJoinsThePathOntoTheBaseURL(t *testing.T) {
	srv, capt := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	tests := map[string]struct {
		base string
		path string
		want string
	}{
		"leading slash":    {srv.URL, "/api/v1/users", "/api/v1/users"},
		"no leading slash": {srv.URL, "api/v1/users", "/api/v1/users"},
		"base with slash":  {srv.URL + "/", "/api/v1/users", "/api/v1/users"},
		"base with prefix": {srv.URL + "/api", "/v1/users", "/api/v1/users"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			before := capt.len()
			if err := newClient(tt.base).JSON(t.Context(), http.MethodGet, tt.path, nil, nil); err != nil {
				t.Fatalf("JSON() error = %v, want nil", err)
			}

			calls := capt.all()
			if len(calls) != before+1 {
				t.Fatalf("calls = %d, want %d", len(calls), before+1)
			}
			if got := calls[before].path; got != tt.want {
				t.Errorf("path = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStatusMapsToCode(t *testing.T) {
	srv, _ := serve(t, status)
	client := newClient(srv.URL, func(c *config.OutboundConfig) { c.MaxAttempts = 1 })

	tests := map[int]apperror.Code{
		http.StatusInternalServerError: apperror.CodeUnavailable,
		http.StatusBadGateway:          apperror.CodeUnavailable,
		http.StatusServiceUnavailable:  apperror.CodeUnavailable,
		http.StatusGatewayTimeout:      apperror.CodeUnavailable,
		http.StatusTooManyRequests:     apperror.CodeUnavailable,
		http.StatusRequestTimeout:      apperror.CodeUnavailable,

		http.StatusBadRequest:          apperror.CodeInternal,
		http.StatusUnauthorized:        apperror.CodeInternal,
		http.StatusForbidden:           apperror.CodeInternal,
		http.StatusNotFound:            apperror.CodeInternal,
		http.StatusConflict:            apperror.CodeInternal,
		http.StatusUnprocessableEntity: apperror.CodeInternal,
	}

	for code, want := range tests {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			err := client.JSON(t.Context(), http.MethodGet, "/status/"+strconv.Itoa(code), nil, nil)
			if err == nil {
				t.Fatalf("JSON() error = nil, want %s", want)
			}

			var appErr *apperror.Error
			if !errors.As(err, &appErr) {
				t.Fatalf("error is %T, want *apperror.Error", err)
			}
			if appErr.Code != want {
				t.Errorf("Code = %s, want %s", appErr.Code, want)
			}
		})
	}
}

func TestResponseErrorSurvivesAsTheCause(t *testing.T) {
	srv, _ := serve(t, status)
	client := newClient(srv.URL, func(c *config.OutboundConfig) { c.MaxAttempts = 1 })

	err := client.JSON(t.Context(), http.MethodGet, "/status/404", nil, nil)

	var respErr *ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("errors.As(*ResponseError) = false, err = %v", err)
	}
	if respErr.Status != http.StatusNotFound {
		t.Errorf("Status = %d, want 404", respErr.Status)
	}
	if respErr.Method != http.MethodGet {
		t.Errorf("Method = %q, want GET", respErr.Method)
	}
	if !strings.Contains(respErr.URL, "/status/404") {
		t.Errorf("URL = %q, want it to contain the path that failed", respErr.URL)
	}
	if respErr.Body != failBody {
		t.Errorf("Body = %q, want %q", respErr.Body, failBody)
	}
}

func TestDownstreamBodyNeverReachesDetails(t *testing.T) {
	srv, _ := serve(t, status)
	client := newClient(srv.URL, func(c *config.OutboundConfig) { c.MaxAttempts = 1 })

	for _, code := range []int{400, 404, 500, 503} {
		err := client.JSON(t.Context(), http.MethodGet, "/status/"+strconv.Itoa(code), nil, nil)

		var appErr *apperror.Error
		if !errors.As(err, &appErr) {
			t.Fatalf("%d: error is %T, want *apperror.Error", code, err)
		}
		if appErr.Details != nil {
			t.Errorf("%d: Details = %v, want nil", code, appErr.Details)
		}
		if strings.Contains(appErr.Message, failBody) {
			t.Errorf("%d: Message = %q leaks the downstream body", code, appErr.Message)
		}
	}
}

func TestUndecodableSuccessBodyIsInternal(t *testing.T) {
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html>not json</html>`))
	})

	var got payload
	err := newClient(srv.URL).JSON(t.Context(), http.MethodGet, "/users/abc", nil, &got)
	if err == nil {
		t.Fatal("JSON() error = nil, want an error")
	}
	if !apperror.IsCode(err, apperror.CodeInternal) {
		t.Errorf("code = %v, want %s", err, apperror.CodeInternal)
	}
}

func TestUnreachableDownstreamIsUnavailable(t *testing.T) {
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {})
	dead := srv.URL
	srv.Close()

	client := newClient(dead, func(c *config.OutboundConfig) { c.MaxAttempts = 1 })
	err := client.JSON(t.Context(), http.MethodGet, "/x", nil, nil)
	if err == nil {
		t.Fatal("JSON() error = nil, want an error")
	}
	if !apperror.IsCode(err, apperror.CodeUnavailable) {
		t.Errorf("code = %v, want %s", err, apperror.CodeUnavailable)
	}
}

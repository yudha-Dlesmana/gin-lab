package router

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/logging"
	"gin-boilerplate/internal/metrics"

	"github.com/gin-gonic/gin"
)

type stubVerifier struct {
	sub string
	err error
}

func (s stubVerifier) Verify(context.Context, string) (string, error) {
	return s.sub, s.err
}

func exemptSwaggerAndRoot(c *gin.Context) bool {
	p := c.Request.URL.Path

	return p == "/" || strings.HasPrefix(p, "/swagger")
}

func guardedEngine(t *testing.T, v stubVerifier, m *metrics.Metrics, env string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	return newEngine(Options{
		Config:  config.AppConfig{Env: env, Name: "gin-boilerplate"},
		API:     []Registrar{fakeModule{prefix: "/thing"}},
		Metrics: m,
		Auth:    v,
	})
}

func useLogs(t *testing.T) *captureLogs {
	t.Helper()

	logs := &captureLogs{Handler: slog.DiscardHandler}
	prev := slog.Default()
	slog.SetDefault(slog.New(logging.New(logs)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return logs
}

func call(t *testing.T, h http.Handler, path, token string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func envelopeCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()

	var envelope struct {
		Error struct {
			Code      string `json:"code"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}

	return envelope.Error.Code
}

func TestAGuardedRouteRejectsARequestWithNoToken(t *testing.T) {
	silenceLogs(t)

	engine := guardedEngine(t, stubVerifier{sub: "user-42"}, nil, "production")

	rec := call(t, engine, "/api/v1/thing/ping", "")

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/thing/ping = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if got := envelopeCode(t, rec); got != string(apperror.CodeUnauthorized) {
		t.Errorf("code = %q, want %q", got, apperror.CodeUnauthorized)
	}
}

func TestARejectedRequestStillReachesTheAccessLog(t *testing.T) {
	logs := useLogs(t)

	engine := guardedEngine(t, stubVerifier{err: errors.New("token is expired")}, nil, "production")

	rec := call(t, engine, "/api/v1/thing/ping", "abc.def.ghi")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	attrs := logs.accessAttrs(t)

	if attrs["status"] != "401" {
		t.Errorf("logged status = %q, want %q: the middleware sits inside Logger precisely so a "+
			"rejection is still a line in the access log", attrs["status"], "401")
	}
	if attrs["request_id"] == "" {
		t.Error("the access log line carries no request_id: the caller quotes the id from the " +
			"401 envelope and nothing in the log can be found from it")
	}
	if attrs["request_id"] != rec.Header().Get("X-Request-Id") {
		t.Errorf("logged request_id = %q, header = %q",
			attrs["request_id"], rec.Header().Get("X-Request-Id"))
	}
}

func TestARejectedRequestIsStillCountedByMetrics(t *testing.T) {
	silenceLogs(t)

	m := metrics.New()
	engine := guardedEngine(t, stubVerifier{err: errors.New("token is expired")}, m, "production")
	admin := NewAdmin([]Registrar{metrics.NewHandler(m)})

	if rec := call(t, engine, "/api/v1/thing/ping", "abc.def.ghi"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	body := scrape(t, admin)
	if !strings.Contains(body, `status="401"`) {
		t.Error(`no series with status="401": a burst of rejected traffic would be invisible on ` +
			"the dashboard, which is exactly when it matters")
	}
	if !strings.Contains(body, `path="/api/v1/thing/ping"`) {
		t.Error("the rejection was recorded without its route: the metrics recorder runs before " +
			"the auth middleware, so the path label must still be the matched route")
	}
}

func TestTheSubjectReachesTheAccessLog(t *testing.T) {
	logs := useLogs(t)

	engine := guardedEngine(t, stubVerifier{sub: "user-42"}, nil, "production")

	if rec := call(t, engine, "/api/v1/thing/ping", "abc.def.ghi"); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	if got := logs.accessAttrs(t)["sub"]; got != "user-42" {
		t.Errorf("logged sub = %q, want %q", got, "user-42")
	}
}

func TestAnAnonymousRequestLogsNoSubjectField(t *testing.T) {
	logs := useLogs(t)

	engine := newEngine(Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	if rec := call(t, engine, "/api/v1/thing/ping", ""); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	if _, present := logs.accessAttrs(t)["sub"]; present {
		t.Error("the access log carries an empty sub for an unauthenticated request")
	}
}

func TestWithoutAVerifierEveryRouteBehavesAsBefore(t *testing.T) {
	silenceLogs(t)

	engine := newEngine(Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	for path, want := range map[string]int{
		"/api/v1/thing/ping": http.StatusOK,
		"/api/v1/thing/nope": http.StatusNotFound,
	} {
		if got := statusFor(t, engine, path); got != want {
			t.Errorf("GET %s = %d, want %d: with AUTH_ENABLED unset the engine must be the one "+
				"that shipped before this middleware existed", path, got, want)
		}
	}
}

func TestTheExemptPathsAreNotGuarded(t *testing.T) {
	silenceLogs(t)

	engine := newEngine(Options{
		Config: config.AppConfig{Env: "development", Name: "gin-boilerplate"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
		Auth:   stubVerifier{err: errors.New("token is expired")},
	})

	for _, path := range []string{"/", "/swagger/index.html"} {
		if got := statusFor(t, engine, path); got == http.StatusUnauthorized {
			t.Errorf("GET %s = 401: the swagger UI cannot send a token, so guarding it makes the "+
				"documentation unreachable in development", path)
		}
	}

	if got := statusFor(t, engine, "/api/v1/thing/ping"); got != http.StatusUnauthorized {
		t.Errorf("GET /api/v1/thing/ping = %d, want %d: the exemption must cover the two "+
			"development routes and nothing else", got, http.StatusUnauthorized)
	}
}

func TestTheAdminEngineIsNeverGuarded(t *testing.T) {
	silenceLogs(t)

	admin := NewAdmin([]Registrar{fakeModule{prefix: "/health"}})

	if got := statusFor(t, admin, "/health/ping"); got != http.StatusOK {
		t.Errorf("GET /health/ping on the admin engine = %d, want %d: kubelet cannot carry a "+
			"token, so a guarded probe endpoint restarts the pod forever", got, http.StatusOK)
	}
}

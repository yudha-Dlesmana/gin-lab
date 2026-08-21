package router_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/http/router"
)

type noRouteEnvelope struct {
	Error struct {
		Code      apperror.Code `json:"code"`
		Message   string        `json:"message"`
		RequestID string        `json:"request_id"`
	} `json:"error"`
}

// Without a NoRoute handler gin answers an unknown path itself, in plain text.
// The status is right either way, so only the body catches the regression.
func assertErrorEnvelope(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json: gin answered the 404 on its own, so a "+
			"client that parses every error as JSON gets plain text on a mistyped URL", ct)
	}

	var body noRouteEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if body.Error.Code != apperror.CodeNotFound {
		t.Errorf("code = %q, want %q", body.Error.Code, apperror.CodeNotFound)
	}
	if body.Error.RequestID == "" {
		t.Error("request_id is empty: the envelope cannot be tied back to its access-log line, " +
			"which is the only place a 404 leaves a trace")
	}
}

func TestAnUnmatchedPathAnswersWithTheErrorEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/nope", nil))

	assertErrorEnvelope(t, rec)
}

// Gin leaves HandleMethodNotAllowed off, so a known path reached with the wrong
// method falls through to NoRoute as well. One handler covers both.
func TestAKnownPathWithTheWrongMethodAnswersWithTheErrorEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/thing/ping", nil))

	assertErrorEnvelope(t, rec)
}

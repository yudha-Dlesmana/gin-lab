package router

import (
	"gin-boilerplate/internal/config"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type fakeModule struct {
	prefix string
}

func (f fakeModule) Prefix() string { return f.prefix }
func (f fakeModule) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/ping", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })
}

func silenceLogs(t *testing.T) {
	t.Helper()

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

func statusFor(t *testing.T, engine *gin.Engine, path string) int {
	t.Helper()

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

	return rec.Code
}

func TestModulesAtTheirOwnPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := New(Options{
		Config: config.AppConfig{Env: "production"},
		System: []Registrar{fakeModule{prefix: "/sys"}},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	for path, want := range map[string]int{
		"/sys/ping":          http.StatusOK,
		"/api/v1/thing/ping": http.StatusOK,
		"/thing/ping":        http.StatusNotFound,
		"/api/v1/sys/ping":   http.StatusNotFound,
	} {
		if got := statusFor(t, engine, path); got != want {
			t.Errorf("GET %s = %d, want %d", path, got, want)
		}
	}
}

func TestDuplicatePrefixPanics(t *testing.T) {
	gin.SetMode(gin.TestMode)

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("New did not panic on duplicate prefix")
		}
		msg, ok := r.(string)
		if !ok || !strings.Contains(msg, "/dup") {
			t.Errorf("panic does not name the offending prefix: %v", r)
		}
	}()

	New(Options{
		Config: config.AppConfig{Env: "production"},
		System: []Registrar{fakeModule{prefix: "/dup"}, fakeModule{prefix: "/dup"}},
	})
}

func TestSwaggerOnlyInDevelopment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	prod := New(Options{Config: config.AppConfig{Env: "production"}})
	if got := statusFor(t, prod, "/swagger/index.html"); got != http.StatusNotFound {
		t.Errorf("swagger reachable in production: status %d, want %d", got, http.StatusNotFound)
	}
	dev := New(Options{Config: config.AppConfig{Env: "development"}})
	if got := statusFor(t, dev, "/swagger/index.html"); got == http.StatusNotFound {
		t.Error("swagger is not served in development")
	}
	if got := statusFor(t, dev, "/"); got != http.StatusTemporaryRedirect {
		t.Errorf("dev root = %d, want %d", got, http.StatusTemporaryRedirect)
	}
}

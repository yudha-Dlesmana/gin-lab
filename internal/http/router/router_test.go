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

type panickingModule struct{}

func (panickingModule) Prefix() string { return "/boom" }
func (panickingModule) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/ping", func(*gin.Context) { panic("boom") })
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

func TestModulesMountUnderTheAPIBasePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := New(Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	for path, want := range map[string]int{
		"/api/v1/thing/ping": http.StatusOK,
		"/thing/ping":        http.StatusNotFound,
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
		API: []Registrar{
			fakeModule{prefix: "/dup"},
			fakeModule{prefix: "/dup"},
		},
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

// Operational routes live on the admin listener so the ingress cannot reach
// them: readiness reports dependency errors verbatim, and pprof will land here
// next. Mounting the same registrar on both engines would undo all of that
// while every probe kept answering 200, so nothing would look broken.
func TestAdminModulesStayOffThePublicEngine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	mods := []Registrar{fakeModule{prefix: "/health"}}

	admin := NewAdmin(mods)
	if got := statusFor(t, admin, "/health/ping"); got != http.StatusOK {
		t.Errorf("admin engine: GET /health/ping = %d, want %d", got, http.StatusOK)
	}

	public := New(Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})
	if got := statusFor(t, public, "/health/ping"); got != http.StatusNotFound {
		t.Errorf("public engine: GET /health/ping = %d, want %d", got, http.StatusNotFound)
	}
	if got := statusFor(t, public, "/api/v1/health/ping"); got != http.StatusNotFound {
		t.Errorf("public engine: GET /api/v1/health/ping = %d, want %d", got, http.StatusNotFound)
	}
}

// The admin engine deliberately runs without Logger and RequestID, and it
// would be easy to drop Recovery along with them. A panic in a readiness
// checker must still come back as a response, or the kubelet reads a dropped
// connection as a dead pod and restarts a process that was only ever serving a
// broken dependency.
func TestAdminEngineRecoversPanics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	admin := NewAdmin([]Registrar{panickingModule{}})

	if got := statusFor(t, admin, "/boom/ping"); got != http.StatusInternalServerError {
		t.Errorf("GET /boom/ping = %d, want %d", got, http.StatusInternalServerError)
	}
}

package router

import (
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/metrics"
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

func scrape(t *testing.T, admin *gin.Engine) string {
	t.Helper()

	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want %d", rec.Code, http.StatusOK)
	}

	return rec.Body.String()
}

// The registry is one object shared by two engines: the recorder on the public
// one, the exposition on the admin one. A field that is carried but never used
// would leave every test above green and every dashboard empty
func TestPublicTrafficReachesTheRegistry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	m := metrics.New()
	public := New(Options{
		Config:  config.AppConfig{Env: "production"},
		API:     []Registrar{fakeModule{prefix: "/thing"}},
		Metrics: m,
	})
	admin := NewAdmin([]Registrar{metrics.NewHandler(m)})

	if got := statusFor(t, public, "/api/v1/thing/ping"); got != http.StatusOK {
		t.Fatalf("GET /api/v1/thing/ping = %d, want %d", got, http.StatusOK)
	}

	if body := scrape(t, admin); !strings.Contains(body, `path="/api/v1/thing/ping"`) {
		t.Error("public traffic never reached the registry: Options.Metrics is carried but unused")
	}
}

// What is measured is business traffic. Counting the scrape and the probes
// would put the admin engine's own latency in the same histogram as the API's,
// and Prometheus scraping itself is a series that only ever describes
// Prometheus
func TestAdminTrafficIsNeverRecorded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	m := metrics.New()
	admin := NewAdmin([]Registrar{
		metrics.NewHandler(m),
		fakeModule{prefix: "/health"},
	})

	if got := statusFor(t, admin, "/health/ping"); got != http.StatusOK {
		t.Fatalf("GET /health/ping = %d, want %d", got, http.StatusOK)
	}
	scrape(t, admin)

	// the second scrape is the one that could show the first
	body := scrape(t, admin)
	for _, unwanted := range []string{`path="/metrics"`, `path="/health/ping"`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("admin traffic was recorded as %s", unwanted)
		}
	}
}

// NewAdmin takes no options at all, so mounting the recorder there is a
// compile error rather than something review has to catch — the same reason
// Options.System was deleted instead of left empty. All a test can add is that
// the public engine gained exactly one middleware and the admin engine none
func TestTheRecorderReachesOnlyThePublicEngine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	plain := New(Options{Config: config.AppConfig{Env: "production"}})
	instrumented := New(Options{
		Config:  config.AppConfig{Env: "production"},
		Metrics: metrics.New(),
	})

	if len(instrumented.Handlers) != len(plain.Handlers)+1 {
		t.Errorf("public middleware = %d with metrics, %d without, want exactly one more",
			len(instrumented.Handlers), len(plain.Handlers))
	}
	if got := len(NewAdmin(nil).Handlers); got != 1 {
		t.Errorf("admin middleware = %d, want 1 (Recovery alone)", got)
	}
}

// Every other test in this file builds a router without metrics. Nil has to
// stay a working router, or the package cannot be constructed in isolation
func TestNilMetricsLeavesTheRouterUsable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	silenceLogs(t)

	engine := New(Options{
		Config: config.AppConfig{Env: "production"},
		API:    []Registrar{fakeModule{prefix: "/thing"}},
	})

	if got := statusFor(t, engine, "/api/v1/thing/ping"); got != http.StatusOK {
		t.Errorf("GET /api/v1/thing/ping = %d, want %d", got, http.StatusOK)
	}
}

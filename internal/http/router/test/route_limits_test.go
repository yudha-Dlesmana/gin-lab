package router_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"
	. "gin-boilerplate/internal/http/router"
)

// limitedModule registers two routes and asks for a tighter quota on one of them.
type limitedModule struct {
	prefix string
	limits map[string]middleware.RouteLimit
}

func (m limitedModule) Prefix() string { return m.prefix }

func (limitedModule) RegisterRoutes(g *gin.RouterGroup) {
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }

	g.POST("/login", ok)
	g.GET("/:id", ok)
}

func (m limitedModule) LimitedRoutes() map[string]middleware.RouteLimit {
	return m.limits
}

func tightLogin() map[string]middleware.RouteLimit {
	return map[string]middleware.RouteLimit{
		"POST /users/login": {Rate: 5, Burst: 5, Period: 15 * time.Minute},
	}
}

// hitAs sends one authenticated request, which is the only kind the limiter still sees.
func hitAs(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, path, nil)
	req = req.WithContext(reqctx.WithSubject(req.Context(), "user-42"))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func limitedEngine(t *testing.T, l middleware.Limiter, mods ...Registrar) *gin.Engine {
	t.Helper()

	return mustEngine(t, Options{
		Config:    config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:       mods,
		RateLimit: limitOptions(l),
	})
}

func TestARouteWithItsOwnQuotaSpendsItsOwnBucket(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 1}
	engine := limitedEngine(t, l, limitedModule{prefix: "/users", limits: tightLogin()})

	if got := hitAs(t, engine, http.MethodPost, "/api/v1/users/login").Code; got != http.StatusOK {
		t.Fatalf("status = %d, want %d", got, http.StatusOK)
	}
	if got := hitAs(t, engine, http.MethodGet, "/api/v1/users/7").Code; got != http.StatusOK {
		t.Fatalf("status = %d, want %d", got, http.StatusOK)
	}

	if len(l.keys) != 2 {
		t.Fatalf("limiter consulted %d times, want 2", len(l.keys))
	}
	if !strings.HasSuffix(l.keys[0], "POST /api/v1/users/login") {
		t.Errorf("key = %q, want the route appended: without it the tighter quota is spent from "+
			"the same bucket as everything else, and the strictest limit silently wins", l.keys[0])
	}
	if l.keys[1] == l.keys[0] {
		t.Errorf("both routes produced %q: a route with its own quota must not share a bucket "+
			"with the routes that have none", l.keys[0])
	}
	if strings.Contains(l.keys[1], "/api/v1/users/7") {
		t.Errorf("key = %q, want no route suffix: a route without an entry belongs in the "+
			"global bucket, and appending its path would give every path a private quota",
			l.keys[1])
	}
}

func TestTheQuotaOfARouteIsTheOneReported(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 1}
	engine := limitedEngine(t, l, limitedModule{prefix: "/users", limits: tightLogin()})

	scoped := hitAs(t, engine, http.MethodPost, "/api/v1/users/login")
	if got := scoped.Header().Get("RateLimit-Limit"); got != "5" {
		t.Errorf("RateLimit-Limit = %q, want %q: the header still reports the global rate, so a "+
			"client pacing itself by it walks straight into the tighter limit", got, "5")
	}

	global := hitAs(t, engine, http.MethodGet, "/api/v1/users/7")
	if got := global.Header().Get("RateLimit-Limit"); got != "100" {
		t.Errorf("RateLimit-Limit = %q, want %q", got, "100")
	}
}

func TestAModuleWithoutLimitsChangesNothing(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 1}
	engine := limitedEngine(t, l, fakeModule{prefix: "/thing"})

	if got := hitAs(t, engine, http.MethodGet, guardedPath).Code; got != http.StatusOK {
		t.Fatalf("status = %d, want %d", got, http.StatusOK)
	}
	if len(l.keys) != 1 || strings.Contains(l.keys[0], guardedPath) {
		t.Errorf("keys = %v, want one without a route suffix", l.keys)
	}
}

func TestAnUnmatchedRouteNeverCarriesARouteSuffix(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 1}
	engine := limitedEngine(t, l, limitedModule{prefix: "/users", limits: tightLogin()})

	if got := hitAs(t, engine, http.MethodGet, "/api/v1/nothing-here").Code; got != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", got, http.StatusNotFound)
	}

	if len(l.keys) != 1 {
		t.Fatalf("limiter consulted %d times, want 1", len(l.keys))
	}
	if strings.Contains(l.keys[0], " ") {
		t.Errorf("key = %q: FullPath is empty for a route that matched nothing, so appending it "+
			"would end the key in a bare method and give every scanned URL its own bucket",
			l.keys[0])
	}
}

func mustPanic(t *testing.T, contains string, build func()) {
	t.Helper()

	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("no panic, want one naming %q", contains)
		}
		msg, ok := r.(string)
		if !ok || !strings.Contains(msg, contains) {
			t.Errorf("panic = %v, want it to name %q", r, contains)
		}
	}()

	build()
}

func TestALimitEntryWithoutAMethodPanics(t *testing.T) {
	silenceLogs(t)

	mustPanic(t, "/users/login", func() {
		limitedEngine(t, &stubLimiter{allowed: 1}, limitedModule{
			prefix: "/users",
			limits: map[string]middleware.RouteLimit{
				"/users/login": {Rate: 5, Burst: 5, Period: time.Minute},
			},
		})
	})
}

func TestALimitThatCanNeverPassPanics(t *testing.T) {
	silenceLogs(t)

	cases := map[string]middleware.RouteLimit{
		"zero burst":  {Rate: 5, Burst: 0, Period: time.Minute},
		"zero period": {Rate: 5, Burst: 5},
	}

	for name, limit := range cases {
		t.Run(name, func(t *testing.T) {
			mustPanic(t, "POST /users/login", func() {
				limitedEngine(t, &stubLimiter{allowed: 1}, limitedModule{
					prefix: "/users",
					limits: map[string]middleware.RouteLimit{"POST /users/login": limit},
				})
			})
		})
	}
}

func TestTwoModulesCannotLimitOneRoute(t *testing.T) {
	silenceLogs(t)

	mustPanic(t, "POST /api/v1/users/login", func() {
		limitedEngine(t, &stubLimiter{allowed: 1},
			limitedModule{prefix: "/users", limits: tightLogin()},
			limitedModule{prefix: "/users2", limits: tightLogin()},
		)
	})
}

func TestAQuotaOnARouteThatDoesNotExistStopsStartup(t *testing.T) {
	silenceLogs(t)

	mustPanic(t, "POST /api/v1/users/signup", func() {
		limitedEngine(t, &stubLimiter{allowed: 1}, limitedModule{
			prefix: "/users",
			limits: map[string]middleware.RouteLimit{
				// The module registers /login, not /signup.
				"POST /users/signup": {Rate: 5, Burst: 5, Period: time.Minute},
			},
		})
	})
}

func TestAQuotaOnAMissingRouteStopsStartupEvenWithTheLimiterOff(t *testing.T) {
	silenceLogs(t)

	mustPanic(t, "POST /api/v1/users/signup", func() {
		mustEngine(t, Options{
			Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
			API: []Registrar{limitedModule{
				prefix: "/users",
				limits: map[string]middleware.RouteLimit{
					"POST /users/signup": {Rate: 5, Burst: 5, Period: time.Minute},
				},
			}},
		})
	})
}

func TestRouteLimitsAreIgnoredWhileTheLimiterIsOff(t *testing.T) {
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{limitedModule{prefix: "/users", limits: tightLogin()}},
	})

	if got := hitAs(t, engine, http.MethodPost, "/api/v1/users/login").Code; got != http.StatusOK {
		t.Errorf("status = %d, want %d: with RATELIMIT_ENABLED unset a declared quota may not "+
			"change how the route behaves", got, http.StatusOK)
	}
}

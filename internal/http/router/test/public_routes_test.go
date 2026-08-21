package router_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gin-boilerplate/internal/config"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/http/router"
)

type publicModule struct{}

func (publicModule) Prefix() string { return "/thing" }

func (publicModule) RegisterRoutes(g *gin.RouterGroup) {
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }

	g.GET("", ok)
	g.GET("/:id", ok)
	g.POST("", ok)
	g.DELETE("/:id", ok)
}

func (m publicModule) PublicRoutes() []string {
	return []string{
		http.MethodGet + " " + m.Prefix(),
		http.MethodGet + " " + m.Prefix() + "/:id",
	}
}

type typoModule struct{ publicModule }

func (typoModule) PublicRoutes() []string { return []string{http.MethodGet + " /thing/:thingID"} }

type methodlessModule struct{ publicModule }

func (methodlessModule) PublicRoutes() []string { return []string{"/thing"} }

func request(t *testing.T, h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func panicOf(t *testing.T, f func()) (msg string) {
	t.Helper()

	defer func() {
		if r := recover(); r != nil {
			msg = strings.TrimSpace(strings.Join(strings.Fields(stringify(r)), " "))
		}
	}()
	f()

	return ""
}

func stringify(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if err, ok := v.(error); ok {
		return err.Error()
	}

	return ""
}

func TestPublicRoutesCollectsOnlyFromModulesThatDeclareThem(t *testing.T) {
	got := PublicRoutes(APIBasePath, []Registrar{publicModule{}, fakeModule{prefix: "/other"}})

	want := map[string]struct{}{
		"GET /api/v1/thing":     {},
		"GET /api/v1/thing/:id": {},
	}

	if len(got) != len(want) {
		t.Fatalf("collected %v, want %v: a module that declares nothing is protected in full, "+
			"which is the only safe default when someone forgets", got, want)
	}
	for key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("%q missing from %v", key, got)
		}
	}
}

func TestPublicRoutesRejectsAnEntryWithNoMethod(t *testing.T) {
	msg := panicOf(t, func() {
		PublicRoutes(APIBasePath, []Registrar{methodlessModule{}})
	})

	if !strings.Contains(msg, "no method") {
		t.Errorf("panic = %q, want one naming the missing method: a path alone would make every "+
			"verb on it public, DELETE included", msg)
	}
}

func TestSkipAuthMatchesTheMethodAsWellAsThePath(t *testing.T) {
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{publicModule{}},
		Auth:   stubVerifier{sub: "user-42"},
	})

	cases := []struct {
		method string
		path   string
		token  string
		want   int
	}{
		{http.MethodGet, "/api/v1/thing", "", http.StatusOK},
		{http.MethodGet, "/api/v1/thing/42", "", http.StatusOK},
		{http.MethodPost, "/api/v1/thing", "", http.StatusUnauthorized},
		{http.MethodDelete, "/api/v1/thing/42", "", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/thing", "abc.def.ghi", http.StatusOK},
		{http.MethodDelete, "/api/v1/thing/42", "abc.def.ghi", http.StatusOK},
	}

	for _, c := range cases {
		if got := request(t, engine, c.method, c.path, c.token).Code; got != c.want {
			t.Errorf("%s %s (token %q) = %d, want %d: the path is the same for the public and the "+
				"protected verb, so anything keyed on the path alone opens the write side",
				c.method, c.path, c.token, got, c.want)
		}
	}
}

func TestAnUnmatchedRouteIsNeverPublic(t *testing.T) {
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{publicModule{}},
		Auth:   stubVerifier{sub: "user-42"},
	})

	if got := request(t, engine, http.MethodGet, "/api/v1/nope", "").Code; got != http.StatusUnauthorized {
		t.Errorf("GET /api/v1/nope = %d, want %d: FullPath is empty for an unmatched request, and "+
			"an empty key must never land in the public set", got, http.StatusUnauthorized)
	}
}

func TestATraversalCannotImpersonateAPublicRoute(t *testing.T) {
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{publicModule{}},
		Auth:   stubVerifier{sub: "user-42"},
	})

	for _, path := range []string{
		"/api/v1/thing/42/../../thing",
		"/api/v1/thing/%2e%2e/thing",
	} {
		if got := request(t, engine, http.MethodDelete, path, "").Code; got == http.StatusOK {
			t.Errorf("DELETE %s = 200: the exemption is matched on the routing pattern, not on the "+
				"raw URL, so a rewritten path must not reach a handler unauthenticated", path)
		}
	}
}

func TestADeclaredPublicRouteThatDoesNotExistStopsStartup(t *testing.T) {
	silenceLogs(t)

	msg := panicOf(t, func() {
		mustEngine(t, Options{
			Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
			API:    []Registrar{typoModule{}},
			Auth:   stubVerifier{sub: "user-42"},
		})
	})

	if !strings.Contains(msg, "declared public but no route matches") {
		t.Errorf("panic = %q, want one naming the unmatched declaration: a typo would otherwise "+
			"leave the route quietly protected, and the only report of it is a user complaining "+
			"that a public endpoint asks for a token", msg)
	}
}

func TestPublicRoutesChangeNothingWhenAuthIsOff(t *testing.T) {
	silenceLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{publicModule{}},
	})

	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/thing"},
		{http.MethodPost, "/api/v1/thing"},
		{http.MethodDelete, "/api/v1/thing/42"},
	} {
		if got := request(t, engine, c.method, c.path, "").Code; got != http.StatusOK {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, got, http.StatusOK)
		}
	}
}

func TestAPublicRouteIsStillRateLimited(t *testing.T) {
	silenceLogs(t)

	l := &stubLimiter{allowed: 1}
	engine := mustEngine(t, Options{
		Config:    config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:       []Registrar{publicModule{}},
		Auth:      stubVerifier{sub: "user-42"},
		RateLimit: limitOptions(l),
	})

	if got := request(t, engine, http.MethodGet, "/api/v1/thing", "").Code; got != http.StatusOK {
		t.Fatalf("status = %d, want %d", got, http.StatusOK)
	}

	if len(l.keys) != 1 {
		t.Fatalf("limiter consulted %d times, want 1: skipping auth must not skip the limiter, "+
			"or the open half of the API is the unmetered half", len(l.keys))
	}
	if !strings.Contains(l.keys[0], ":ip:") {
		t.Errorf("key = %q, want one keyed on the address: a public route has no subject to key on",
			l.keys[0])
	}
}

func TestAPublicRouteLogsNoSubjectEvenWithAToken(t *testing.T) {
	logs := useLogs(t)

	engine := mustEngine(t, Options{
		Config: config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:    []Registrar{publicModule{}},
		Auth:   stubVerifier{sub: "user-42"},
	})

	if got := request(t, engine, http.MethodGet, "/api/v1/thing", "abc.def.ghi").Code; got != http.StatusOK {
		t.Fatalf("status = %d, want %d", got, http.StatusOK)
	}

	if _, present := logs.accessAttrs(t)["sub"]; present {
		t.Error("the access log carries a sub for a public route: the token was verified after " +
			"all, which is optional auth rather than an exemption, and the two have different " +
			"failure modes for a token that is present but invalid")
	}
}

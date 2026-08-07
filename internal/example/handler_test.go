package example

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func query(t *testing.T, raw string) *gin.Context {
	t.Helper()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/examples?"+raw, nil)

	return c
}

// size reaches the repository as the capacity of a preallocated slice, so an
// uncapped value is an allocation the caller picks. Bad numbers fall back to
// the default rather than 400: paging is a hint, not part of the resource's
// identity, and a client that sends ?page=0 wants the first page
func TestPaginationClampsClientInput(t *testing.T) {
	tests := map[string]struct {
		raw      string
		wantPage int
		wantSize int
	}{
		"empty":             {"", 1, defaultPageSize},
		"valid":             {"page=3&size=50", 3, 50},
		"size above cap":    {"size=100000000", 1, maxPageSize},
		"size exactly cap":  {"size=100", 1, maxPageSize},
		"size zero":         {"size=0", 1, defaultPageSize},
		"size negative":     {"size=-5", 1, defaultPageSize},
		"size not a number": {"size=abc", 1, defaultPageSize},
		"page zero":         {"page=0", 1, defaultPageSize},
		"page negative":     {"page=-2", 1, defaultPageSize},
		"page not a number": {"page=abc", 1, defaultPageSize},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			page, size := pagination(query(t, tt.raw))

			if page != tt.wantPage {
				t.Errorf("page = %d, want %d", page, tt.wantPage)
			}
			if size != tt.wantSize {
				t.Errorf("size = %d, want %d", size, tt.wantSize)
			}
		})
	}
}

// The offset handed to the repository has to be zero on the first page. An
// off-by-one here silently skips a record on every listing and nothing errors
func TestFirstPageStartsAtOffsetZero(t *testing.T) {
	page, size := pagination(query(t, ""))

	if offset := (page - 1) * size; offset != 0 {
		t.Errorf("offset on page 1 = %d, want 0", offset)
	}
}

// mounted returns the module's routes on a bare engine, under the same base
// path the router mounts them at.
//
// It stopped going through router.New once that started returning the handler
// already wrapped in its timeout: an http.Handler has no Routes() to read, and
// the engine is deliberately unreachable from outside the package. Nothing is
// lost here — what these two tests own is the shape RegisterRoutes produces,
// and that modules land under /api/v1 at all is router's own test.
func mounted(t *testing.T) *gin.Engine {
	t.Helper()

	h := NewHandler(nil)
	engine := gin.New()
	h.RegisterRoutes(engine.Group("/api/v1").Group(h.Prefix()))

	return engine
}

// Registering the collection under "/" instead of "" would make the routes
// /examples/, leaving bare /examples to a 301 — the same trap the /metrics
// registrar has. Routes are asserted rather than served because Service holds
// concrete *Repository, *Cache and *Storage, so no handler body can run without
// a live Postgres, Redis and MinIO
func TestRoutesAreRegisteredWithoutATrailingSlash(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := mounted(t)

	got := make(map[string]bool)
	for _, r := range engine.Routes() {
		got[r.Method+" "+r.Path] = true
	}

	want := []string{
		"POST /api/v1/examples",
		"GET /api/v1/examples",
		"GET /api/v1/examples/:id",
		"PUT /api/v1/examples/:id",
		"DELETE /api/v1/examples/:id",
		"PUT /api/v1/examples/:id/ava",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("route %q is not registered; registered: %v", w, keysOf(got))
		}
	}
}

// :id must not swallow the sub-resource. Registering /:id and /:id/ava in the
// wrong shape makes gin panic at startup or route the avatar upload into Get,
// and either way it is the router that decides, not the handler
func TestAvatarRouteIsNotSwallowedByTheIDRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := mounted(t)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/examples/abc/ava", nil))

	// GET is not registered on the avatar path, so gin must not fall through to
	// GET /:id with id="abc/ava"
	if rec.Code == http.StatusOK {
		t.Error("GET on the avatar path was served by the :id route")
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

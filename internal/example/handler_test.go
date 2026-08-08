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

func TestFirstPageStartsAtOffsetZero(t *testing.T) {
	page, size := pagination(query(t, ""))

	if offset := (page - 1) * size; offset != 0 {
		t.Errorf("offset on page 1 = %d, want 0", offset)
	}
}

func mounted(t *testing.T) *gin.Engine {
	t.Helper()

	h := NewHandler(nil)
	engine := gin.New()
	h.RegisterRoutes(engine.Group("/api/v1").Group(h.Prefix()))

	return engine
}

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

func TestAvatarRouteIsNotSwallowedByTheIDRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := mounted(t)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/examples/abc/ava", nil))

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

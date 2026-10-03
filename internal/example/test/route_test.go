package example_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/config"
	. "gin-boilerplate/internal/example"
	"gin-boilerplate/internal/http/router"
)

func modules() []router.Registrar {
	return []router.Registrar{NewResourceHandler(nil), NewRequestHandler(nil)}
}

func engine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	e, err := router.NewEngine(router.Options{
		Config: config.AppConfig{Name: "test", Env: "production"},
		API:    modules(),
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	return e
}

func TestEveryRouteIsMountedUnderTheAPIPrefix(t *testing.T) {
	got := []string{}
	for _, r := range engine(t).Routes() {
		got = append(got, r.Method+" "+r.Path)
	}

	for _, want := range []string{
		"GET /api/v1/resources",
		"GET /api/v1/resources/:code",
		"POST /api/v1/requests",
		"GET /api/v1/requests",
		"GET /api/v1/requests/:id",
		"POST /api/v1/requests/:id/receipt",
		"POST /api/v1/requests/:id/cancel",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not registered (have %v)", want, got)
		}
	}
}

func TestOnlyTheCatalogReadsArePublic(t *testing.T) {
	public := slices.Sorted(maps.Keys(router.PublicRoutes("/api/v1", modules())))

	want := []string{"GET /api/v1/resources", "GET /api/v1/resources/:code"}
	if !slices.Equal(public, want) {
		t.Errorf("public routes = %v, want %v: anything else here skips authentication", public, want)
	}
}

func receiptUpload(t *testing.T, field string, content []byte) *httptest.ResponseRecorder {
	t.Helper()

	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile(field, "receipt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(content)
	_ = w.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/requests/r1/receipt", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	engine(t).ServeHTTP(rec, req)

	return rec
}

func errorOf(t *testing.T, rec *httptest.ResponseRecorder) (code, field string) {
	t.Helper()

	var env struct {
		Error struct {
			Code    string `json:"code"`
			Details []struct {
				Field string `json:"field"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if len(env.Error.Details) > 0 {
		field = env.Error.Details[0].Field
	}

	return env.Error.Code, field
}

func TestAReceiptIsCheckedBeforeAnythingIsStored(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 64)...)
	huge := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, MaxReceiptBytes)...)

	cases := map[string]struct {
		field   string
		content []byte
		status  int
		code    string
	}{
		"no file field": {"other", png, http.StatusUnprocessableEntity, "VALIDATION_FAILED"},
		"plain text":    {"file", []byte("hello, receipt"), http.StatusUnprocessableEntity, "VALIDATION_FAILED"},
		"html":          {"file", []byte("<html><body>x</body></html>"), http.StatusUnprocessableEntity, "VALIDATION_FAILED"},
		"over the cap":  {"file", huge, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rec := receiptUpload(t, c.field, c.content)

			if rec.Code != c.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, c.status, rec.Body.String())
			}
			code, field := errorOf(t, rec)
			if code != c.code {
				t.Errorf("code = %s, want %s", code, c.code)
			}
			if c.status == http.StatusUnprocessableEntity && field != "file" {
				t.Errorf("field = %q, want file", field)
			}
		})
	}
}

func TestAReceiptMustBeMultipart(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/requests/r1/receipt", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine(t).ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422: %s", rec.Code, rec.Body.String())
	}
}

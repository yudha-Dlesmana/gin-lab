package response

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// newContext builds a gin context backed by a recorder. Error reads
// c.Request.Context(), so the request must be set.
func newContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	return c, rec
}

// silenceLogs discards slog output so failing-path tests stay readable.
func silenceLogs(t *testing.T) {
	t.Helper()

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

// decode unmarshals the recorded body into a generic map so tests can assert
// on the exact JSON keys, including absent ones.
func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
	}

	return out
}

// errorObject returns the "error" object, failing when the envelope is wrong.
func errorObject(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	obj, ok := decode(t, rec)["error"].(map[string]any)
	if !ok {
		t.Fatalf("body has no error object: %s", rec.Body.String())
	}

	return obj
}

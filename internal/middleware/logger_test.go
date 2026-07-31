package middleware

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// capture collects every record written through slog during one test.
type capture struct {
	slog.Handler
	records []slog.Record
}

func (c *capture) Enabled(context.Context, slog.Level) bool { return true }

func (c *capture) Handle(_ context.Context, r slog.Record) error {
	c.records = append(c.records, r)
	return nil
}

// useCapture installs a capturing logger and restores the previous one.
func useCapture(t *testing.T) *capture {
	t.Helper()

	h := &capture{Handler: slog.NewTextHandler(io.Discard, nil)}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return h
}

// attrsOf flattens a record's attributes for assertions.
func attrsOf(r slog.Record) map[string]string {
	out := make(map[string]string)
	r.Attrs(func(a slog.Attr) bool {
		out[a.Key] = a.Value.String()
		return true
	})

	return out
}

func TestLoggerRecordsRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := useCapture(t)

	engine := gin.New()
	engine.Use(Logger(), RequestID())
	engine.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ping", nil))

	if len(logs.records) != 1 {
		t.Fatalf("len(records) = %d, want 1", len(logs.records))
	}

	attrs := attrsOf(logs.records[0])

	if attrs["status"] != "200" {
		t.Errorf("status = %q, want %q", attrs["status"], "200")
	}
	if attrs["request_id"] == "" {
		t.Error("record carries no request ID")
	}
}

func TestLoggerSkipsConfiguredPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := useCapture(t)

	engine := gin.New()
	engine.Use(Logger("/health/live"))
	engine.GET("/health/live", func(c *gin.Context) { c.Status(http.StatusOK) })

	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/health/live", nil))

	if len(logs.records) != 0 {
		t.Errorf("len(records) = %d, want 0 for a skipped path", len(logs.records))
	}
}

func TestLoggerLevelForServerError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := useCapture(t)

	engine := gin.New()
	engine.Use(Logger())
	engine.GET("/boom", func(c *gin.Context) { c.Status(http.StatusInternalServerError) })

	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))

	if len(logs.records) != 1 {
		t.Fatalf("len(records) = %d, want 1", len(logs.records))
	}
	if got := logs.records[0].Level; got < slog.LevelInfo {
		t.Errorf("level = %v, below Info means production drops 5xx access logs", got)
	}
}

func TestLoggerRecordsFinalStatusOnPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := useCapture(t)

	engine := gin.New()
	engine.Use(Logger(), Recovery(), RequestID())
	engine.GET("/boom", func(c *gin.Context) { panic("kaboom") })

	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))

	var access *slog.Record
	for i := range logs.records {
		if logs.records[i].Message == "request" {
			access = &logs.records[i]
		}
	}
	if access == nil {
		t.Fatal("no access log record")
	}
	if got := attrsOf(*access)["status"]; got != "500" {
		t.Errorf("access log status = %q, want %q", got, "500")
	}
}

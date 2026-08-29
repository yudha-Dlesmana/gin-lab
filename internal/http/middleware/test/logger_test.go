package middleware_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gin-boilerplate/internal/logging"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"

	. "gin-boilerplate/internal/http/middleware"
)

type capture struct {
	slog.Handler
	records []slog.Record
}

func (c *capture) Enabled(context.Context, slog.Level) bool { return true }

func (c *capture) Handle(_ context.Context, r slog.Record) error {
	c.records = append(c.records, r)
	return nil
}

func useCapture(t *testing.T) *capture {
	t.Helper()

	h := &capture{Handler: slog.DiscardHandler}
	prev := slog.Default()
	slog.SetDefault(slog.New(logging.NewContextHandler(h)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return h
}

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

func TestLoggerReportsATimedOutRequestAsGatewayTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := useCapture(t)

	engine := gin.New()
	engine.Use(Logger())
	engine.GET("/slow", func(c *gin.Context) { <-c.Request.Context().Done() })

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()

	engine.ServeHTTP(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/slow", nil).WithContext(ctx),
	)

	if len(logs.records) != 1 {
		t.Fatalf("len(records) = %d, want 1", len(logs.records))
	}

	if got := attrsOf(logs.records[0])["status"]; got != "504" {
		t.Errorf("status = %q, want %q: the line reports what the handler left behind, "+
			"not what the client received", got, "504")
	}
	if got := logs.records[0].Level; got != slog.LevelWarn {
		t.Errorf("level = %v, want %v: a timeout that logs at INFO is a failure nothing "+
			"will ever query for", got, slog.LevelWarn)
	}
}

func TestLatencyCarriesItsUnitInJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	engine := gin.New()
	engine.Use(Logger())
	engine.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ping", nil))

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("unmarshal %s: %v", buf.String(), err)
	}

	latency, ok := line["latency"].(string)
	if !ok {
		t.Fatalf("latency = %#v, want a string: slog.Duration writes raw nanoseconds in "+
			"JSON and nothing on the line says so", line["latency"])
	}
	if _, err := time.ParseDuration(latency); err != nil {
		t.Errorf("latency = %q, want something time.ParseDuration accepts", latency)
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

func TestLoggerCarriesTraceAndSpanID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := useCapture(t)

	traceID, err := trace.TraceIDFromHex("0af7651916cd43dd8448eb211c80319c")
	if err != nil {
		t.Fatalf("TraceIDFromHex: %v", err)
	}
	spanID, err := trace.SpanIDFromHex("b7ad6b7169203331")
	if err != nil {
		t.Fatalf("SpanIDFromHex: %v", err)
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	})

	engine := gin.New()

	engine.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(trace.ContextWithSpanContext(c.Request.Context(), sc))
		c.Next()
	}, Logger())
	engine.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ping", nil))

	if len(logs.records) != 1 {
		t.Fatalf("len(records) = %d, want 1", len(logs.records))
	}

	attrs := attrsOf(logs.records[0])
	if got := attrs["trace_id"]; got != traceID.String() {
		t.Errorf("trace_id = %q, want %q", got, traceID.String())
	}
	if got := attrs["span_id"]; got != spanID.String() {
		t.Errorf("span_id = %q, want %q", got, spanID.String())
	}
}

func TestLoggerOmitsTraceIDWithoutASpan(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logs := useCapture(t)

	engine := gin.New()
	engine.Use(Logger())
	engine.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ping", nil))

	if len(logs.records) != 1 {
		t.Fatalf("len(records) = %d, want 1", len(logs.records))
	}

	attrs := attrsOf(logs.records[0])
	for _, key := range []string{"trace_id", "span_id"} {
		if got, ok := attrs[key]; ok {
			t.Errorf("%s is present without a span: %q", key, got)
		}
	}
}

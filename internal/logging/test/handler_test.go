package logging_test

import (
	"context"
	"log/slog"
	"testing"

	"gin-boilerplate/internal/http/reqctx"

	"go.opentelemetry.io/otel/trace"

	. "gin-boilerplate/internal/logging"
)

type capture struct {
	slog.Handler
	attrs   []slog.Attr
	records []slog.Record
}

func (c *capture) Enabled(context.Context, slog.Level) bool { return true }

func (c *capture) Handle(_ context.Context, r slog.Record) error {
	c.records = append(c.records, r)

	return nil
}

func (c *capture) WithAttrs(attrs []slog.Attr) slog.Handler {
	c.attrs = append(c.attrs, attrs...)

	return c
}

func (c *capture) WithGroup(string) slog.Handler { return c }

func newCapture() *capture {
	return &capture{Handler: slog.DiscardHandler}
}

func attrsOf(t *testing.T, c *capture) map[string]string {
	t.Helper()

	if len(c.records) != 1 {
		t.Fatalf("records = %d, want 1", len(c.records))
	}

	out := make(map[string]string)
	for _, a := range c.attrs {
		out[a.Key] = a.Value.String()
	}
	c.records[0].Attrs(func(a slog.Attr) bool {
		out[a.Key] = a.Value.String()

		return true
	})

	return out
}

func tracedContext(t *testing.T) (context.Context, trace.SpanContext) {
	t.Helper()

	traceID, err := trace.TraceIDFromHex("0af7651916cd43dd8448eb211c80319c")
	if err != nil {
		t.Fatalf("TraceIDFromHex: %v", err)
	}
	spanID, err := trace.SpanIDFromHex("b7ad6b7169203331")
	if err != nil {
		t.Fatalf("SpanIDFromHex: %v", err)
	}

	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID,
		SpanID:  spanID,
		Remote:  true,
	})

	ctx := trace.ContextWithSpanContext(context.Background(), sc)

	return reqctx.WithRequestID(ctx, "req-123"), sc
}

func TestIDsAreAddedFromTheContext(t *testing.T) {
	c := newCapture()
	ctx, sc := tracedContext(t)

	slog.New(NewContextHandler(c)).InfoContext(ctx, "query failed")

	got := attrsOf(t, c)

	if got["request_id"] != "req-123" {
		t.Errorf("request_id = %q, want %q", got["request_id"], "req-123")
	}
	if got["trace_id"] != sc.TraceID().String() {
		t.Errorf("trace_id = %q, want %q", got["trace_id"], sc.TraceID())
	}
	if got["span_id"] != sc.SpanID().String() {
		t.Errorf("span_id = %q, want %q", got["span_id"], sc.SpanID())
	}
}

func TestNothingIsAddedWithoutAContext(t *testing.T) {
	c := newCapture()

	slog.New(NewContextHandler(c)).InfoContext(context.Background(), "listening")

	for key := range attrsOf(t, c) {
		t.Errorf("attribute %q was added to a record with no request and no span", key)
	}
}

func TestAZeroSpanContextIsNotWrittenOut(t *testing.T) {
	c := newCapture()
	ctx := trace.ContextWithSpanContext(context.Background(), trace.SpanContext{})

	slog.New(NewContextHandler(c)).InfoContext(ctx, "request")

	got := attrsOf(t, c)
	if _, present := got["trace_id"]; present {
		t.Errorf("trace_id = %q, want the attribute absent", got["trace_id"])
	}
}

func TestWithAttrsKeepsTheWrapper(t *testing.T) {
	c := newCapture()
	ctx, _ := tracedContext(t)

	base := slog.New(NewContextHandler(c)).With(slog.String("service", "gin-boilerplate"))
	base.InfoContext(ctx, "listening")

	got := attrsOf(t, c)

	if got["service"] != "gin-boilerplate" {
		t.Errorf("service = %q, want it preserved through the wrapper", got["service"])
	}
	if got["request_id"] != "req-123" {
		t.Error("With() unwrapped the handler: every record after startup loses its ids")
	}
}

func TestWithGroupKeepsTheWrapper(t *testing.T) {
	c := newCapture()
	ctx, _ := tracedContext(t)

	slog.New(NewContextHandler(c)).WithGroup("db").InfoContext(ctx, "query failed")

	if _, ok := attrsOf(t, c)["request_id"]; !ok {
		t.Error("WithGroup() unwrapped the handler")
	}
}

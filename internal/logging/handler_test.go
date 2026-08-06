package logging

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"gin-boilerplate/internal/http/reqctx"

	"go.opentelemetry.io/otel/trace"
)

// capture is the handler under the wrapper: it keeps whatever record reaches it,
// which is the only way to see what the wrapper added.
//
// WithAttrs and WithGroup are defined rather than left to the embedded handler
// for the same reason the wrapper defines them — the promoted versions return a
// *TextHandler and the capture drops out of the chain. Here that meant zero
// records instead of a failed assertion, which is the same trap one layer down.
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
	return &capture{Handler: slog.NewTextHandler(io.Discard, nil)}
}

// attrsOf merges what With() baked into the handler with what the record
// carries: slog keeps the two apart, and a caller reading the log cannot tell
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

// A context carrying a span and a request id, built the way a request would.
// The ids are the W3C example vector so a failure prints something recognisable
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

// The whole point: a call site that knows only ctx — gorm's logger, a cache
// warning — gets the ids without asking. Before this handler existed those lines
// carried nothing that tied them to the request that produced them
func TestIDsAreAddedFromTheContext(t *testing.T) {
	c := newCapture()
	ctx, sc := tracedContext(t)

	slog.New(New(c)).InfoContext(ctx, "query failed")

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

// Startup logs, shutdown logs and anything outside a request have no ids. Empty
// attributes on those lines would be noise on every line the service writes
// before it serves anything
func TestNothingIsAddedWithoutAContext(t *testing.T) {
	c := newCapture()

	slog.New(New(c)).InfoContext(context.Background(), "listening")

	for key := range attrsOf(t, c) {
		t.Errorf("attribute %q was added to a record with no request and no span", key)
	}
}

// An invalid span context is what a request carries when tracing is disabled —
// present, but all zeroes. Writing those out gives every line a trace_id of
// 00000000000000000000000000000000, which reads as a real id and joins nothing
func TestAZeroSpanContextIsNotWrittenOut(t *testing.T) {
	c := newCapture()
	ctx := trace.ContextWithSpanContext(context.Background(), trace.SpanContext{})

	slog.New(New(c)).InfoContext(ctx, "request")

	got := attrsOf(t, c)
	if _, present := got["trace_id"]; present {
		t.Errorf("trace_id = %q, want the attribute absent", got["trace_id"])
	}
}

// The trap this wrapper is one line away from. Embedding slog.Handler satisfies
// the interface, and the promoted WithAttrs returns the *inner* handler — so
// slog.New(New(h)).With(...), which is exactly what setupLogger does with the
// service name and version, would hand back a bare handler and drop the ids from
// every record for the rest of the process.
//
// Nothing fails loudly when that happens. The wrapper is installed, the code
// reads correctly, and the logs are simply never joinable again
func TestWithAttrsKeepsTheWrapper(t *testing.T) {
	c := newCapture()
	ctx, _ := tracedContext(t)

	base := slog.New(New(c)).With(slog.String("service", "gin-boilerplate"))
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

	slog.New(New(c)).WithGroup("db").InfoContext(ctx, "query failed")

	if _, ok := attrsOf(t, c)["request_id"]; !ok {
		t.Error("WithGroup() unwrapped the handler")
	}
}

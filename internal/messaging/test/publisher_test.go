package messaging_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"
	. "gin-boilerplate/internal/messaging"

	amqp "github.com/rabbitmq/amqp091-go"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type recordedResults struct {
	results []string
}

func (r *recordedResults) Published(result string) {
	r.results = append(r.results, result)
}

func (r *recordedResults) only(t *testing.T, want string) {
	t.Helper()

	if len(r.results) != 1 {
		t.Fatalf("results = %v, want exactly one %q: a publish that reports twice or not at all "+
			"makes the ratio alert meaningless", r.results, want)
	}
	if r.results[0] != want {
		t.Errorf("result = %q, want %q", r.results[0], want)
	}
}

// disconnected is a publisher over a supervisor that never dialled: every path
// through Publish that does not need a live channel can be exercised here.
func disconnected(t *testing.T) (*Publisher, *recordedResults) {
	t.Helper()

	rec := &recordedResults{}

	return NewPublisher(New(Options{}), "events", time.Second, rec), rec
}

func TestPublishingWithoutABrokerIsAnError(t *testing.T) {
	p, rec := disconnected(t)

	err := p.Publish(context.Background(), "order.created", map[string]string{"id": "1"})
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Publish() error = %v, want %v", err, ErrNotConnected)
	}
	rec.only(t, ResultFailed)
}

func TestABodyThatCannotBeEncodedNeverReachesTheBroker(t *testing.T) {
	p, rec := disconnected(t)

	err := p.Publish(context.Background(), "order.created", make(chan int))
	if err == nil {
		t.Fatal("Publish() = nil for a body json cannot encode")
	}
	if errors.Is(err, ErrNotConnected) {
		t.Error("the encoding failure was reported as a broker failure: marshalling has to fail " +
			"before a channel is ever asked for, or a bad payload looks like an outage")
	}
	rec.only(t, ResultFailed)
}

func TestAClosedPublisherRefusesToPublish(t *testing.T) {
	p, rec := disconnected(t)

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := p.Publish(context.Background(), "order.created", nil); !errors.Is(err, ErrNoPublisher) {
		t.Errorf("Publish() error = %v, want %v: shutdown closes the publisher before the broker "+
			"connection, and a late publish must not resurrect a channel", err, ErrNoPublisher)
	}
	rec.only(t, ResultFailed)
}

func TestARecorderIsOptional(t *testing.T) {
	p := NewPublisher(New(Options{}), "events", time.Second, nil)

	if err := p.Publish(context.Background(), "order.created", nil); err == nil {
		t.Fatal("Publish() = nil without a broker")
	}
}

func TestAChannelFromAReplacedConnectionIsNotReused(t *testing.T) {
	live := make(chan struct{})

	if !Stale(nil) {
		t.Error("stale(nil) = false: a publisher that never built a channel has nothing to reuse")
	}
	if Stale(live) {
		t.Error("stale() = true for the current generation: the channel would be rebuilt on every " +
			"publish, one round trip each")
	}

	close(live)

	if !Stale(live) {
		t.Error("stale() = false after the connection was replaced: the publisher would keep " +
			"writing to a channel that died with its connection")
	}
}

func TestHeadersCarryTheTraceAndTheRequestID(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })

	tp := sdktrace.NewTracerProvider()
	ctx, span := tp.Tracer("test").Start(context.Background(), "publish")
	defer span.End()

	ctx = reqctx.WithRequestID(ctx, "req-123")

	table := Inject(ctx, nil)

	if _, ok := table["traceparent"]; !ok {
		t.Errorf("headers = %v, want a traceparent: without it the consumer starts a new trace "+
			"and the two halves of the work never join", table)
	}
	if got := table[middleware.HeaderRequestID]; got != "req-123" {
		t.Errorf("%s = %v, want %q", middleware.HeaderRequestID, got, "req-123")
	}

	back := Extract(context.Background(), table)

	if got := reqctx.RequestID(back); got != "req-123" {
		t.Errorf("request id after extract = %q, want %q", got, "req-123")
	}
	if got := trace.SpanContextFromContext(back).TraceID(); got != span.SpanContext().TraceID() {
		t.Errorf("trace id after extract = %v, want %v", got, span.SpanContext().TraceID())
	}
}

func TestInjectLeavesExistingHeadersAlone(t *testing.T) {
	table := Inject(context.Background(), amqp.Table{"x-tenant": "acme"})

	if got := table["x-tenant"]; got != "acme" {
		t.Errorf("x-tenant = %v, want %q: inject has to add to the caller's table, not replace it",
			got, "acme")
	}
}

func TestExtractSurvivesAMessageWithNoHeaders(t *testing.T) {
	ctx := Extract(context.Background(), nil)

	if got := reqctx.RequestID(ctx); got != "" {
		t.Errorf("request id = %q from a message with no headers", got)
	}
}

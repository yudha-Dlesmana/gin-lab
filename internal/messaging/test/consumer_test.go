package messaging_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"

	amqp "github.com/rabbitmq/amqp091-go"

	. "gin-boilerplate/internal/messaging"
)

type acknowledgements struct {
	acked    int
	nacked   int
	requeued bool
}

func (a *acknowledgements) Ack(uint64, bool) error { a.acked++; return nil }

func (a *acknowledgements) Nack(_ uint64, _ bool, requeue bool) error {
	a.nacked++
	a.requeued = a.requeued || requeue

	return nil
}

func (a *acknowledgements) Reject(uint64, bool) error { return nil }

type consumeResults struct {
	results []string
}

func (c *consumeResults) Consumed(result string) {
	c.results = append(c.results, result)
}

func (c *consumeResults) only(t *testing.T, want string) {
	t.Helper()

	if len(c.results) != 1 {
		t.Fatalf("results = %v, want exactly one %q: a delivery counted twice or not at all "+
			"makes the dead-letter ratio unreadable", c.results, want)
	}
	if c.results[0] != want {
		t.Errorf("result = %q, want %q", c.results[0], want)
	}
}

func consumerFor(t *testing.T, handlers map[string]Handler, timeout time.Duration) (*Consumer, *consumeResults) {
	t.Helper()

	rec := &consumeResults{}

	return NewConsumer(ConsumerOptions{
		Conn:           New(Options{}),
		Queue:          "gin-boilerplate",
		Handlers:       handlers,
		HandlerTimeout: timeout,
		Recorder:       rec,
	}), rec
}

func delivery(a amqp.Acknowledger, routingKey string, headers amqp.Table) amqp.Delivery {
	return amqp.Delivery{
		Acknowledger: a,
		RoutingKey:   routingKey,
		MessageId:    "msg-1",
		Headers:      headers,
		Body:         []byte(`{"id":"1"}`),
	}
}

func TestAHandledMessageIsAcknowledgedOnce(t *testing.T) {
	c, rec := consumerFor(t, map[string]Handler{
		"order.created": func(context.Context, Message) error { return nil },
	}, time.Second)

	acks := &acknowledgements{}
	c.Handle(context.Background(), delivery(acks, "order.created", nil))

	if acks.acked != 1 || acks.nacked != 0 {
		t.Errorf("acked = %d, nacked = %d, want 1 and 0: an unacknowledged message holds its "+
			"prefetch slot until the connection dies", acks.acked, acks.nacked)
	}
	rec.only(t, ResultHandled)
}

func TestAFailedHandlerDeadLettersWithoutRequeueing(t *testing.T) {
	c, rec := consumerFor(t, map[string]Handler{
		"order.created": func(context.Context, Message) error { return errors.New("boom") },
	}, time.Second)

	acks := &acknowledgements{}
	c.Handle(context.Background(), delivery(acks, "order.created", nil))

	if acks.nacked != 1 || acks.acked != 0 {
		t.Errorf("acked = %d, nacked = %d, want 0 and 1", acks.acked, acks.nacked)
	}
	if acks.requeued {
		t.Error("the message was requeued: a poison message comes straight back and burns the " +
			"consumer on it forever, which is why the dead-letter exchange exists")
	}
	rec.only(t, ResultRejected)
}

func TestARoutingKeyNobodyHandlesIsDeadLettered(t *testing.T) {
	c, rec := consumerFor(t, map[string]Handler{
		"order.created": func(context.Context, Message) error { return nil },
	}, time.Second)

	acks := &acknowledgements{}
	c.Handle(context.Background(), delivery(acks, "order.shipped", nil))

	if acks.nacked != 1 || acks.acked != 0 {
		t.Errorf("acked = %d, nacked = %d, want 0 and 1: acknowledging a message no handler "+
			"claimed makes a forgotten registration invisible", acks.acked, acks.nacked)
	}
	rec.only(t, ResultUnhandled)
}

func TestAHandlerThatOverrunsItsDeadlineIsDeadLettered(t *testing.T) {
	c, rec := consumerFor(t, map[string]Handler{
		"order.created": func(ctx context.Context, _ Message) error {
			<-ctx.Done()

			return ctx.Err()
		},
	}, 20*time.Millisecond)

	acks := &acknowledgements{}
	done := make(chan struct{})
	go func() {
		defer close(done)

		c.Handle(context.Background(), delivery(acks, "order.created", nil))
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handle never returned: without a deadline one stuck handler stops the queue for good")
	}

	if acks.nacked != 1 {
		t.Errorf("nacked = %d, want 1", acks.nacked)
	}
	rec.only(t, ResultRejected)
}

func TestTheHandlerSeesThePublishersRequestID(t *testing.T) {
	var seen string

	c, _ := consumerFor(t, map[string]Handler{
		"order.created": func(ctx context.Context, _ Message) error {
			seen = reqctx.RequestID(ctx)

			return nil
		},
	}, time.Second)

	headers := amqp.Table{middleware.HeaderRequestID: "req-abc"}
	c.Handle(context.Background(), delivery(&acknowledgements{}, "order.created", headers))

	if seen != "req-abc" {
		t.Errorf("request id in the handler = %q, want %q: the consumer's logs are the only "+
			"place the publishing request can be joined to the work it caused", seen, "req-abc")
	}
}

func TestTheHandlerSeesTheMessageWithoutItsDeliveryTag(t *testing.T) {
	var got Message

	c, _ := consumerFor(t, map[string]Handler{
		"order.created": func(_ context.Context, m Message) error {
			got = m

			return nil
		},
	}, time.Second)

	c.Handle(context.Background(), delivery(&acknowledgements{}, "order.created", nil))

	if got.RoutingKey != "order.created" || got.MessageID != "msg-1" {
		t.Errorf("message = %+v, want the routing key and message id carried through", got)
	}
	if string(got.Body) != `{"id":"1"}` {
		t.Errorf("body = %q", got.Body)
	}
}

func TestStopReturnsWhenTheBrokerWasNeverThere(t *testing.T) {
	c, _ := consumerFor(t, map[string]Handler{}, time.Second)

	c.Start(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v: shutdown waits on this before closing the connection, so a consumer "+
			"that cannot stop turns every deploy into a SIGKILL", err)
	}
}

func TestStopIsSafeTwice(t *testing.T) {
	c, _ := consumerFor(t, map[string]Handler{}, time.Second)
	c.Start(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := c.Stop(ctx); err != nil {
		t.Fatalf("first Stop: %v", err)
	}
	if err := c.Stop(ctx); err != nil {
		t.Errorf("second Stop: %v: closing an already closed channel panics, so the guard has "+
			"to survive shutdown running twice", err)
	}
}

func TestStopBeforeStartDoesNotWaitForAGoroutineThatNeverRan(t *testing.T) {
	c, _ := consumerFor(t, map[string]Handler{}, time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	start := time.Now()
	if err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop before Start: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Errorf("Stop took %v: a signal that arrives before Run stalls shutdown for the whole "+
			"SHUTDOWN_TIMEOUT", elapsed)
	}
}

func TestStopWaitsForTheSubscriptionItStarted(t *testing.T) {
	c, _ := consumerFor(t, map[string]Handler{}, time.Second)

	c.Start(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	select {
	case <-c.Finished():
	default:
		t.Error("Stop returned while the consume loop was still running: the message in flight " +
			"is cut off when closeAll shuts the connection a moment later, and shutdown reports " +
			"a clean drain that never happened")
	}
}

func TestStartIsSafeTwice(t *testing.T) {
	c, _ := consumerFor(t, map[string]Handler{}, time.Second)

	c.Start(context.Background())
	c.Start(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := c.Stop(ctx); err != nil {
		t.Errorf("Stop: %v: two Starts means two goroutines, and the second one closing finished "+
			"panics with close of closed channel", err)
	}
}

package messaging_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"
	. "gin-boilerplate/internal/messaging"

	amqp "github.com/rabbitmq/amqp091-go"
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

// consumeResults is written by the consume goroutine and read by the test, so the
// integration cases need the lock even though the unit cases never race.
type consumeResults struct {
	mu      sync.Mutex
	results []string
}

func (c *consumeResults) Consumed(result string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.results = append(c.results, result)
}

func (c *consumeResults) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]string(nil), c.results...)
}

func (c *consumeResults) only(t *testing.T, want string) {
	t.Helper()

	results := c.snapshot()
	if len(results) != 1 {
		t.Fatalf("results = %v, want exactly one %q: a delivery counted twice or not at all "+
			"makes the dead-letter ratio unreadable", results, want)
	}
	if results[0] != want {
		t.Errorf("result = %q, want %q", results[0], want)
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

const retryExchange = "gin-boilerplate.events.retry"

type republishCall struct {
	ctxErr     error
	exchange   string
	routingKey string
	msg        amqp.Publishing
}

type republisher struct {
	mu    sync.Mutex
	calls []republishCall
	err   error
}

func (r *republisher) Republish(ctx context.Context, exchange, routingKey string, msg amqp.Publishing) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls = append(r.calls, republishCall{
		ctxErr:     ctx.Err(),
		exchange:   exchange,
		routingKey: routingKey,
		msg:        msg,
	})

	return r.err
}

// unitMaxAttempts is the one budget every unit case runs under. Three is the smallest number that
// has a first attempt, a middle one, and a last one, which is every branch the consumer takes.
const unitMaxAttempts = 3

func retryingConsumer(t *testing.T, handler Handler, timeout time.Duration, rep *republisher) (*Consumer, *consumeResults) {
	t.Helper()

	rec := &consumeResults{}

	return NewConsumer(ConsumerOptions{
		Conn:           New(Options{}),
		Queue:          "gin-boilerplate",
		Handlers:       map[string]Handler{"order.created": handler},
		HandlerTimeout: timeout,
		Recorder:       rec,
		Republisher:    rep,
		RetryExchange:  retryExchange,
		MaxAttempt:     unitMaxAttempts,
		RetryDelay:     1500 * time.Millisecond,
	}), rec
}

func failing(err error) Handler {
	return func(context.Context, Message) error { return err }
}

func TestAFailureWithAttemptsLeftIsRepublishedThenAcknowledged(t *testing.T) {
	rep := &republisher{}
	c, rec := retryingConsumer(t, failing(errors.New("db unavailable")), time.Second, rep)

	acks := &acknowledgements{}
	headers := amqp.Table{"traceparent": "00-abc-def-01", "X-Request-Id": "req-1"}
	d := delivery(acks, "order.created", headers)
	d.ContentType = "application/json"
	d.DeliveryMode = amqp.Persistent
	d.Type = "order.created"
	c.Handle(context.Background(), d)

	if len(rep.calls) != 1 {
		t.Fatalf("republished %d times, want 1", len(rep.calls))
	}
	call := rep.calls[0]
	if call.exchange != retryExchange {
		t.Errorf("exchange = %q, want %q: anything else skips the delay queue", call.exchange, retryExchange)
	}
	if call.routingKey != "order.created" {
		t.Errorf("routing key = %q: the retry queue dead-letters back with this key, so a "+
			"different one lands on a handler that never asked for it", call.routingKey)
	}
	if call.msg.Expiration != "1500" {
		t.Errorf("expiration = %q, want %q: RetryDelay in whole milliseconds", call.msg.Expiration, "1500")
	}
	if got := call.msg.Headers[AttemptHeader]; got != int32(2) {
		t.Errorf("%s = %#v, want int32(2): amqp091 decodes a 32-bit integer back as int32, and "+
			"any other type reads as attempt 1 forever", AttemptHeader, got)
	}
	if call.msg.Headers["traceparent"] != "00-abc-def-01" || call.msg.Headers["X-Request-Id"] != "req-1" {
		t.Errorf("headers = %v: the retry must stay on the original trace and request id", call.msg.Headers)
	}
	if call.msg.MessageId != "msg-1" || string(call.msg.Body) != `{"id":"1"}` {
		t.Errorf("message id = %q, body = %q: a retry is the same message, not a new one",
			call.msg.MessageId, call.msg.Body)
	}
	if call.msg.ContentType != "application/json" || call.msg.DeliveryMode != amqp.Persistent || call.msg.Type != "order.created" {
		t.Errorf("properties = %q/%d/%q: a transient copy is lost if the broker restarts during the delay",
			call.msg.ContentType, call.msg.DeliveryMode, call.msg.Type)
	}
	if _, touched := headers[AttemptHeader]; touched {
		t.Error("the delivery's own header table was written to: the copy has to be a new map")
	}
	if acks.acked != 1 || acks.nacked != 0 {
		t.Errorf("acked = %d, nacked = %d, want 1 and 0: the copy is in the retry queue, so the "+
			"original has to go, or it is dead-lettered and the message exists twice", acks.acked, acks.nacked)
	}
	rec.only(t, ResultRetried)
}

func TestADeliveryWithoutHeadersCanStillBeRetried(t *testing.T) {
	rep := &republisher{}
	c, rec := retryingConsumer(t, failing(errors.New("boom")), time.Second, rep)

	c.Handle(context.Background(), delivery(&acknowledgements{}, "order.created", nil))

	if len(rep.calls) != 1 {
		t.Fatalf("republished %d times, want 1: a producer outside this service may send no "+
			"headers at all, and writing into a nil map panics", len(rep.calls))
	}
	rec.only(t, ResultRetried)
}

func TestTheLastAttemptIsDeadLettered(t *testing.T) {
	rep := &republisher{}
	c, rec := retryingConsumer(t, failing(errors.New("boom")), time.Second, rep)

	acks := &acknowledgements{}
	c.Handle(context.Background(), delivery(acks, "order.created", amqp.Table{AttemptHeader: int32(3)}))

	if len(rep.calls) != 0 {
		t.Errorf("republished on attempt 3 of 3: the message circles forever and never reaches the DLQ")
	}
	if acks.nacked != 1 || acks.acked != 0 || acks.requeued {
		t.Errorf("acked = %d, nacked = %d, requeued = %v, want 0, 1, false", acks.acked, acks.nacked, acks.requeued)
	}
	rec.only(t, ResultRejected)
}

func TestAPermanentErrorSkipsTheRetries(t *testing.T) {
	for name, err := range map[string]error{
		"wrapped once":  fmt.Errorf("%w: %w", ErrPermanent, errors.New("bad json")),
		"wrapped twice": fmt.Errorf("decode order: %w", fmt.Errorf("%w: bad json", ErrPermanent)),
	} {
		t.Run(name, func(t *testing.T) {
			rep := &republisher{}
			c, rec := retryingConsumer(t, failing(err), time.Second, rep)

			acks := &acknowledgements{}
			c.Handle(context.Background(), delivery(acks, "order.created", nil))

			if len(rep.calls) != 0 {
				t.Errorf("republished a permanent failure: it can only fail again, %d more times", 2)
			}
			if acks.nacked != 1 || acks.acked != 0 {
				t.Errorf("acked = %d, nacked = %d, want 0 and 1", acks.acked, acks.nacked)
			}
			rec.only(t, ResultRejected)
		})
	}
}

func TestAFailedRepublishDeadLettersInsteadOfLosingTheMessage(t *testing.T) {
	rep := &republisher{err: errors.New("channel closed")}
	c, rec := retryingConsumer(t, failing(errors.New("boom")), time.Second, rep)

	acks := &acknowledgements{}
	c.Handle(context.Background(), delivery(acks, "order.created", nil))

	if acks.acked != 0 {
		t.Error("acknowledged although the copy never reached the retry queue: the message is gone")
	}
	if acks.nacked != 1 || acks.requeued {
		t.Errorf("nacked = %d, requeued = %v, want 1 and false: the DLQ is the only place left "+
			"that keeps it without looping", acks.nacked, acks.requeued)
	}
	rec.only(t, ResultRejected)
}

func TestAHandlerThatTimedOutIsStillRetried(t *testing.T) {
	rep := &republisher{}
	c, rec := retryingConsumer(t, func(ctx context.Context, _ Message) error {
		<-ctx.Done()

		return ctx.Err()
	}, 20*time.Millisecond, rep)

	c.Handle(context.Background(), delivery(&acknowledgements{}, "order.created", nil))

	if len(rep.calls) != 1 {
		t.Fatalf("republished %d times, want 1", len(rep.calls))
	}
	if err := rep.calls[0].ctxErr; err != nil {
		t.Errorf("Republish got a context that was already done (%v): the real publisher returns "+
			"ctx.Err() before sending, so a slow handler would never be retried", err)
	}
	rec.only(t, ResultRetried)
}

func TestTheHandlerSeesWhichAttemptThisIs(t *testing.T) {
	for name, tc := range map[string]struct {
		headers amqp.Table
		want    int
	}{
		"first delivery": {nil, 1},
		"third delivery": {amqp.Table{AttemptHeader: int32(3)}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			var got int
			c, _ := retryingConsumer(t, func(_ context.Context, m Message) error {
				got = m.Attempt

				return nil
			}, time.Second, &republisher{})

			c.Handle(context.Background(), delivery(&acknowledgements{}, "order.created", tc.headers))

			if got != tc.want {
				t.Errorf("Attempt = %d, want %d: Redelivered stays false on every retry, so this "+
					"is the only thing that tells the handler", got, tc.want)
			}
		})
	}
}

func TestWithoutARepublisherAFailureStillGoesStraightToTheDLQ(t *testing.T) {
	rec := &consumeResults{}
	c := NewConsumer(ConsumerOptions{
		Conn:           New(Options{}),
		Queue:          "gin-boilerplate",
		Handlers:       map[string]Handler{"order.created": failing(errors.New("boom"))},
		HandlerTimeout: time.Second,
		Recorder:       rec,
		MaxAttempt:     5,
		RetryDelay:     time.Second,
	})

	acks := &acknowledgements{}
	c.Handle(context.Background(), delivery(acks, "order.created", nil))

	if acks.nacked != 1 || acks.acked != 0 {
		t.Errorf("acked = %d, nacked = %d, want 0 and 1: MaxAttempt with nowhere to republish "+
			"must not panic on a nil interface", acks.acked, acks.nacked)
	}
	rec.only(t, ResultRejected)
}

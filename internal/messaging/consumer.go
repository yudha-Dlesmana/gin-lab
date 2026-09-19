package messaging

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strconv"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	ResultHandled   = "handled"
	ResultUnhandled = "unhandled"
	ResultRejected  = "rejected"
	ResultRetried   = "retried"

	AttemptHeader = "x-retry-attempt"

	defaultHandlerTimeout = 30 * time.Second
	resubscribeDelay      = time.Second
)

var (
	ErrPermanent        = errors.New("messaging: permanent failure")
	errDeliveriesClosed = errors.New("messaging: the broker stopped delivering")
)

type Message struct {
	RoutingKey  string
	MessageID   string
	Redelivered bool
	Attempt     int
	Body        []byte
}

type Republisher interface {
	Republish(ctx context.Context, exchange, routingKey string, msg amqp.Publishing) error
}

type Handler func(ctx context.Context, m Message) error

type ConsumeRecorder interface {
	Consumed(result string)
}

type nopConsumerRecorder struct{}

func (nopConsumerRecorder) Consumed(string) {}

type ConsumerOptions struct {
	Conn           *Conn
	Queue          string
	Tag            string
	Prefetch       int
	Handlers       map[string]Handler
	HandlerTimeout time.Duration
	Recorder       ConsumeRecorder
	Republisher    Republisher
	RetryExchange  string
	MaxAttempt     int
	RetryDelay     time.Duration
}

type Consumer struct {
	opts ConsumerOptions

	started   chan struct{}
	stop      chan struct{}
	finished  chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once
}

func NewConsumer(o ConsumerOptions) *Consumer {
	if o.Recorder == nil {
		o.Recorder = nopConsumerRecorder{}
	}
	if o.HandlerTimeout <= 0 {
		o.HandlerTimeout = defaultHandlerTimeout
	}
	if o.Tag == "" {
		o.Tag = o.Queue
	}
	if o.MaxAttempt < 1 || o.Republisher == nil {
		o.MaxAttempt = 1
	}

	return &Consumer{
		opts:     o,
		started:  make(chan struct{}),
		stop:     make(chan struct{}),
		finished: make(chan struct{}),
	}
}

func (c *Consumer) Start(ctx context.Context) {
	c.startOnce.Do(func() {
		lifetime := context.WithoutCancel(ctx)
		close(c.started)

		go func() {
			defer close(c.finished)

			c.run(lifetime)
		}()
	})
}

func (c *Consumer) run(ctx context.Context) {
	for {
		generation := c.opts.Conn.Reconnected()

		if err := c.consume(ctx); err != nil && !c.stopping() {
			slog.WarnContext(ctx, "rabbitmq consumer stopped",
				slog.String("queue", c.opts.Queue),
				slog.String("error", err.Error()))
		}
		if c.stopping() {
			return
		}

		select {
		case <-c.stop:
			return
		case <-generation:
		case <-time.After(resubscribeDelay):
		}
	}
}
func (c *Consumer) consume(ctx context.Context) error {
	ch, err := c.opts.Conn.Channel()
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()

	if err := ch.Qos(c.opts.Prefetch, 0, false); err != nil {
		return fmt.Errorf("set prefetch: %w", err)
	}

	deliveries, err := ch.ConsumeWithContext(ctx, c.opts.Queue, c.opts.Tag, false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume %s: %w", c.opts.Queue, err)
	}
	slog.InfoContext(ctx, "rabbitmq consumer started",
		slog.String("queue", c.opts.Queue),
	)
	for {
		select {
		case <-c.stop:
			return nil
		case delivery, ok := <-deliveries:
			if !ok {
				return errDeliveriesClosed
			}
			c.handle(ctx, delivery)
		}
	}
}
func (c *Consumer) handle(ctx context.Context, d amqp.Delivery) {
	ctx = extract(ctx, d.Headers)

	ctx, span := otel.Tracer("gin-boilerplate/messaging").Start(ctx,
		"consume "+d.RoutingKey,
		trace.WithSpanKind(trace.SpanKindConsumer),
	)
	defer span.End()

	handler, ok := c.opts.Handlers[d.RoutingKey]
	if !ok {
		slog.WarnContext(ctx, "no handler for routing key, dead-lettering",
			slog.String("routing_key", d.RoutingKey),
			slog.String("message_id", d.MessageId))
		c.reject(ctx, d, ResultUnhandled)

		return
	}

	handlerCtx, cancel := context.WithTimeout(ctx, c.opts.HandlerTimeout)
	defer cancel()

	if err := handler(handlerCtx, message(d)); err != nil {
		span.RecordError(err)
		c.fail(ctx, d, err)

		return
	}

	if err := d.Ack(false); err != nil {
		slog.ErrorContext(ctx, "acknowledging a handled message failed",
			slog.String("routing_key", d.RoutingKey),
			slog.String("error", err.Error()))
	}
	c.opts.Recorder.Consumed(ResultHandled)
}
func (c *Consumer) fail(ctx context.Context, d amqp.Delivery, err error) {
	attempt := attemptOf(d)
	permanent := errors.Is(err, ErrPermanent)

	if permanent || attempt >= c.opts.MaxAttempt {
		slog.ErrorContext(ctx, "message handler failed, dead-lettering",
			slog.String("routing_key", d.RoutingKey),
			slog.String("message_id", d.MessageId),
			slog.Int("attempt", attempt),
			slog.Bool("permanent", permanent),
			slog.Bool("redelivered", d.Redelivered),
			slog.String("error", err.Error()))
		c.reject(ctx, d, ResultRejected)

		return
	}
	if rerr := c.retry(ctx, d, attempt+1); rerr != nil {
		slog.ErrorContext(ctx, "scheduling a retry failed, dead-lettering",
			slog.String("routing_key", d.RoutingKey),
			slog.String("message_id", d.MessageId),
			slog.Int("attempt", attempt),
			slog.String("error", err.Error()),
			slog.String("retry_error", rerr.Error()))
		c.reject(ctx, d, ResultRejected)

		return
	}

	slog.WarnContext(ctx, "message handler failed, retrying",
		slog.String("routing_key", d.RoutingKey),
		slog.String("message_id", d.MessageId),
		slog.Int("attempt", attempt),
		slog.String("retry_in", c.opts.RetryDelay.String()),
		slog.String("error", err.Error()))
	if err := d.Ack(false); err != nil {
		slog.ErrorContext(ctx, "acknowledging a retried message failed",
			slog.String("routing_key", d.RoutingKey),
			slog.String("error", err.Error()))
	}
	c.opts.Recorder.Consumed(ResultRetried)
}
func (c *Consumer) retry(ctx context.Context, d amqp.Delivery, next int) error {
	headers := make(amqp.Table, len(d.Headers)+1)
	maps.Copy(headers, d.Headers)
	headers[AttemptHeader] = int32(next)

	return c.opts.Republisher.Republish(ctx, c.opts.RetryExchange, d.RoutingKey, amqp.Publishing{
		Headers:         headers,
		ContentType:     d.ContentType,
		ContentEncoding: d.ContentEncoding,
		DeliveryMode:    d.DeliveryMode,
		Priority:        d.Priority,
		CorrelationId:   d.CorrelationId,
		ReplyTo:         d.ReplyTo,
		Expiration:      strconv.FormatInt(c.opts.RetryDelay.Milliseconds(), 10),
		MessageId:       d.MessageId,
		Timestamp:       d.Timestamp,
		Type:            d.Type,
		AppId:           d.AppId,
		Body:            d.Body,
	})
}
func attemptOf(d amqp.Delivery) int {
	if n, ok := d.Headers[AttemptHeader].(int32); ok && n > 1 {
		return int(n)
	}
	return 1
}
func (c *Consumer) reject(ctx context.Context, d amqp.Delivery, result string) {
	if err := d.Nack(false, false); err != nil {
		slog.ErrorContext(ctx, "dead-lettering a message failed",
			slog.String("routing_key", d.RoutingKey),
			slog.String("error", err.Error()))
	}
	c.opts.Recorder.Consumed(result)
}
func (c *Consumer) Stop(ctx context.Context) error {
	c.stopOnce.Do(func() { close(c.stop) })

	select {
	case <-c.started:
	default:
		return nil
	}

	select {
	case <-c.finished:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for the consumer to drain: %w", ctx.Err())
	}
}
func (c *Consumer) stopping() bool {
	select {
	case <-c.stop:
		return true
	default:
		return false
	}
}
func message(d amqp.Delivery) Message {
	return Message{
		RoutingKey:  d.RoutingKey,
		MessageID:   d.MessageId,
		Redelivered: d.Redelivered,
		Attempt:     attemptOf(d),
		Body:        d.Body,
	}
}

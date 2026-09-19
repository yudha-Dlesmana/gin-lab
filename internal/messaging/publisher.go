package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/rs/xid"

	amqp "github.com/rabbitmq/amqp091-go"
)

var (
	ErrNacked      = errors.New("messaging: the broker refused the message")
	ErrUnroutable  = errors.New("messaging: no queue is bound for this routing key")
	ErrNoPublisher = errors.New("messaging: publisher is closed")
)

const (
	ResultPublished  = "published"
	ResultNacked     = "nacked"
	ResultUnroutable = "unroutable"
	ResultFailed     = "failed"
)

type Recorder interface {
	Published(result string)
}

type nopRecorder struct{}

func (nopRecorder) Published(string) {}

type Publisher struct {
	conn       *Conn
	exchange   string
	timeout    time.Duration
	rec        Recorder
	mu         sync.Mutex
	ch         *amqp.Channel
	returns    <-chan amqp.Return
	generation <-chan struct{}
	closed     bool
}

func NewPublisher(c *Conn, exchange string, timeout time.Duration, rec Recorder) *Publisher {
	if rec == nil {
		rec = nopRecorder{}
	}
	return &Publisher{conn: c, exchange: exchange, timeout: timeout, rec: rec}
}

func (p *Publisher) Publish(ctx context.Context, routingKey string, body any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		p.rec.Published(ResultFailed)

		return fmt.Errorf("marshal %s: %w", routingKey, err)
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	result, err := p.send(ctx, p.exchange, routingKey, amqp.Publishing{
		Headers:      inject(ctx, amqp.Table{}),
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    xid.New().String(),
		Timestamp:    time.Now().UTC(),
		Type:         routingKey,
		Body:         payload,
	})

	p.rec.Published(result)

	return err
}

func (p *Publisher) Republish(ctx context.Context, exchange, routingKey string, msg amqp.Publishing) error {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	_, err := p.send(ctx, exchange, routingKey, msg)

	return err
}

func (p *Publisher) send(ctx context.Context, exchange, routingKey string, msg amqp.Publishing) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	ch, returns, err := p.channel()
	if err != nil {
		return ResultFailed, err
	}

	confirm, err := ch.PublishWithDeferredConfirmWithContext(ctx, exchange, routingKey, true, false, msg)
	if err != nil {
		p.discard()

		return ResultFailed, fmt.Errorf("await confirm for %s: %w", routingKey, err)
	}
	acked, err := confirm.WaitContext(ctx)
	if err != nil {
		p.discard()

		return ResultFailed, fmt.Errorf("await confirm for %s: %w", routingKey, err)
	}
	if !acked {
		return ResultNacked, fmt.Errorf("%w: %s", ErrNacked, routingKey)
	}
	select {
	case <-returns:
		return ResultUnroutable, fmt.Errorf("%w: %s", ErrUnroutable, routingKey)
	default:
	}

	return ResultPublished, nil
}

func (p *Publisher) channel() (*amqp.Channel, <-chan amqp.Return, error) {
	if p.closed {
		return nil, nil, ErrNoPublisher
	}
	if p.ch != nil && !p.ch.IsClosed() && !stale(p.generation) {
		return p.ch, p.returns, nil
	}
	p.discard()

	generation := p.conn.Reconnected()

	ch, err := p.conn.Channel()
	if err != nil {
		return nil, nil, err
	}
	if err := ch.Confirm(false); err != nil {
		_ = ch.Close()

		return nil, nil, fmt.Errorf("put the channel in confirm mode: %w", err)
	}

	p.ch = ch
	p.returns = ch.NotifyReturn(make(chan amqp.Return, 1))
	p.generation = generation

	return p.ch, p.returns, nil
}

func (p *Publisher) discard() {
	if p.ch != nil {
		_ = p.ch.Close()
		p.ch = nil
		p.returns = nil
		p.generation = nil
	}
}

func (p *Publisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.closed = true
	p.discard()

	return nil
}

func stale(generation <-chan struct{}) bool {
	if generation == nil {
		return true
	}
	select {
	case <-generation:
		return true
	default:
		return false
	}
}

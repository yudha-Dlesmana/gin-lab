package messaging

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

var ErrNotConnected = errors.New("messaging: no live broker connection")

type Connection interface {
	Channel() (*amqp.Channel, error)
	NotifyClose(chan *amqp.Error) chan *amqp.Error
	IsClosed() bool
	Close() error
}

type Options struct {
	Dial      func(ctx context.Context) (Connection, error)
	Declare   func(ch *amqp.Channel) error
	BaseDelay time.Duration
	MaxDelay  time.Duration
}

const dialTimeout = 15 * time.Second

type Conn struct {
	opts      Options
	mu        sync.RWMutex
	conn      Connection
	reconnect chan struct{}
	done      chan struct{}
	stopOnce  sync.Once
	wg        sync.WaitGroup
}

func New(o Options) *Conn {
	return &Conn{
		opts:      o,
		reconnect: make(chan struct{}),
		done:      make(chan struct{}),
	}
}

func (c *Conn) Start(ctx context.Context) error {
	conn, err := c.connect(ctx)
	if err != nil {
		return err
	}
	c.swap(conn)

	lifetime := context.WithoutCancel(ctx)

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()

		c.supervise(lifetime)
	}()

	return nil
}
func (c *Conn) supervise(ctx context.Context) {
	for {
		conn := c.current()
		if conn == nil {
			return
		}
		lost := conn.NotifyClose(make(chan *amqp.Error, 1))

		select {
		case <-c.done:
			return
		case <-ctx.Done():
			return
		case reason, ok := <-lost:
			if c.stopping() {
				return
			}
			slog.WarnContext(ctx, "rabbitmq connection lost",
				slog.String("reason", closeReason(reason, ok)))
		}

		next, err := c.redial(ctx)
		if err != nil {
			return
		}
		c.swap(next)
		slog.InfoContext(ctx, "rabbitmq reconnected")
	}
}
func (c *Conn) redial(ctx context.Context) (Connection, error) {
	delay := c.opts.BaseDelay
	for {
		if err := c.sleep(ctx, jitter(delay)); err != nil {
			return nil, err
		}

		conn, err := c.dialOnce(ctx)
		if err == nil {
			return conn, nil
		}
		slog.WarnContext(ctx, "rabbitmq reconnect failed",
			slog.String("error", err.Error()),
			slog.String("retry_in", delay.String()),
		)
		delay = min(delay*2, c.opts.MaxDelay)
	}
}
func (c *Conn) dialOnce(ctx context.Context) (Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()

	return c.connect(ctx)
}
func (c *Conn) connect(ctx context.Context) (Connection, error) {
	conn, err := c.opts.Dial(ctx)
	if err != nil {
		return nil, err
	}
	if c.opts.Declare == nil {
		return conn, nil
	}

	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()

		return nil, fmt.Errorf("open channel for topology: %w", err)
	}
	defer func() { _ = ch.Close() }()

	if err := c.opts.Declare(ch); err != nil {
		_ = conn.Close()

		return nil, err
	}

	return conn, nil
}
func (c *Conn) Channel() (*amqp.Channel, error) {
	conn := c.current()
	if conn == nil || conn.IsClosed() {
		return nil, ErrNotConnected
	}

	return conn.Channel()
}
func (c *Conn) Reconnected() <-chan struct{} {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.reconnect
}
func (c *Conn) Live() bool {
	conn := c.current()

	return conn != nil && !conn.IsClosed()
}
func (c *Conn) Close() error {
	c.stopOnce.Do(func() { close(c.done) })
	c.wg.Wait()

	conn := c.current()
	if conn == nil || conn.IsClosed() {
		return nil
	}
	return conn.Close()
}
func (c *Conn) current() Connection {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.conn
}
func (c *Conn) swap(conn Connection) {
	c.mu.Lock()
	previous := c.reconnect
	c.conn = conn
	c.reconnect = make(chan struct{})
	c.mu.Unlock()

	close(previous)
}
func (c *Conn) stopping() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}
func (c *Conn) sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return ErrNotConnected
	}
}

func jitter(d time.Duration) time.Duration {
	half := d / 2

	return half + time.Duration(rand.Int64N(int64(half)+1))
}
func closeReason(err *amqp.Error, delivered bool) string {
	switch {
	case err != nil:
		return err.Error()
	case delivered:
		return "closed without a reason"
	default:
		return "connection was already closed"
	}
}

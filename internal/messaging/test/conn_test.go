package messaging_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "gin-boilerplate/internal/messaging"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	settle    = 150 * time.Millisecond
	patiently = 2 * time.Second
)

// fakeConnection stands in for *amqp.Connection: the supervisor only ever asks
// it to hand out channels, report closure, and close.
type fakeConnection struct {
	mu       sync.Mutex
	watchers []chan *amqp.Error
	closed   bool
	channels int
	chanErr  error
}

func (f *fakeConnection) Channel() (*amqp.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.channels++

	return nil, f.chanErr
}

func (f *fakeConnection) IsClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.closed
}

func (f *fakeConnection) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closed = true

	return nil
}

// NotifyClose mirrors amqp091: a receiver registered on an already-closed
// connection is closed rather than written to.
func (f *fakeConnection) NotifyClose(c chan *amqp.Error) chan *amqp.Error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.closed {
		close(c)

		return c
	}
	f.watchers = append(f.watchers, c)

	return c
}

// kill drops the connection the way a broker restart does.
func (f *fakeConnection) kill() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closed = true
	for _, w := range f.watchers {
		w <- &amqp.Error{Code: amqp.ConnectionForced, Reason: "CONNECTION_FORCED"}
		close(w)
	}
	f.watchers = nil
}

type broker struct {
	conn  *Conn
	dials *atomic.Int64
	live  chan *fakeConnection
}

// startBroker wires a Conn onto a dialler that hands out fresh fake
// connections, and fails the test if the first dial does not succeed.
func startBroker(t *testing.T) *broker {
	t.Helper()

	b := &broker{dials: &atomic.Int64{}, live: make(chan *fakeConnection, 8)}
	b.conn = New(Options{
		Dial: func(context.Context) (Connection, error) {
			b.dials.Add(1)
			f := &fakeConnection{}
			b.live <- f

			return f, nil
		},
		BaseDelay: 10 * time.Millisecond,
		MaxDelay:  40 * time.Millisecond,
	})

	if err := b.conn.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = b.conn.Close() })

	return b
}

func (b *broker) next(t *testing.T) *fakeConnection {
	t.Helper()

	select {
	case f := <-b.live:
		return f
	case <-time.After(patiently):
		t.Fatal("no connection was dialled")

		return nil
	}
}

func awaitClose(t *testing.T, c <-chan struct{}, why string) {
	t.Helper()

	select {
	case <-c:
	case <-time.After(patiently):
		t.Fatal(why)
	}
}

func TestALostConnectionIsReplaced(t *testing.T) {
	b := startBroker(t)
	first := b.next(t)

	again := b.conn.Reconnected()
	first.kill()

	awaitClose(t, again, "the supervisor never replaced the connection: every publish and every "+
		"consumer stays dead until the pod is restarted by hand")

	if got := b.dials.Load(); got != 2 {
		t.Errorf("dials = %d, want 2", got)
	}
	if !b.conn.Live() {
		t.Error("Live() = false after a successful reconnect")
	}
}

func TestEachGenerationGetsItsOwnSignal(t *testing.T) {
	b := startBroker(t)

	for range 3 {
		conn := b.next(t)
		again := b.conn.Reconnected()
		conn.kill()

		awaitClose(t, again, "a later reconnect did not signal: Reconnected has to be re-armed "+
			"on every swap, or consumers rebuild their channel once and never again")
	}
}

func TestAConnectionWeClosedIsNotDialledAgain(t *testing.T) {
	b := startBroker(t)
	b.next(t)

	if err := b.conn.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	before := b.dials.Load()

	time.Sleep(settle)

	if got := b.dials.Load(); got != before {
		t.Errorf("dials = %d after Close, want it to stop at %d: our own close reads exactly like "+
			"a broker restart, and a supervisor that cannot tell them apart reconnects during "+
			"shutdown", got, before)
	}
}

func TestCloseHangsUpOnTheBroker(t *testing.T) {
	b := startBroker(t)
	conn := b.next(t)

	if err := b.conn.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !conn.IsClosed() {
		t.Error("the connection outlived Close: the socket and its heartbeat goroutine leak for " +
			"the rest of the process")
	}
	if b.conn.Live() {
		t.Error("Live() = true after Close")
	}
}

func TestCloseIsSafeTwice(t *testing.T) {
	b := startBroker(t)
	b.next(t)

	if err := b.conn.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := b.conn.Close(); err != nil {
		t.Errorf("second Close: %v: shutdown runs every closer, and app.closeAll has no idea "+
			"whether something else already closed this one", err)
	}
}

func TestTheSupervisorOutlivesTheBootContext(t *testing.T) {
	var dials atomic.Int64
	live := make(chan *fakeConnection, 4)

	c := New(Options{
		Dial: func(context.Context) (Connection, error) {
			dials.Add(1)
			f := &fakeConnection{}
			live <- f

			return f, nil
		},
		BaseDelay: 10 * time.Millisecond,
		MaxDelay:  40 * time.Millisecond,
	})

	// cmd/server hands app.New a ten-second startup context and cancels it once
	// the app is built. Supervising under it would stop every reconnect there.
	boot, cancel := context.WithCancel(context.Background())
	if err := c.Start(boot); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	cancel()

	first := <-live
	again := c.Reconnected()
	first.kill()

	awaitClose(t, again, "the supervisor died with the boot context: reconnects stop seconds "+
		"after startup and nothing says so")

	if got := dials.Load(); got != 2 {
		t.Errorf("dials = %d, want 2", got)
	}
}

func TestAFirstDialThatFailsStopsTheApp(t *testing.T) {
	boom := errors.New("no broker")

	c := New(Options{
		Dial:      func(context.Context) (Connection, error) { return nil, boom },
		BaseDelay: time.Millisecond,
		MaxDelay:  time.Millisecond,
	})

	err := c.Start(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("Start = %v, want %v: a misconfigured broker has to stop the pod at boot, not "+
			"leave it serving traffic it cannot publish for", err, boom)
	}
	if c.Live() {
		t.Error("Live() = true after a failed Start")
	}
}

func TestReconnectKeepsTryingUntilTheBrokerReturns(t *testing.T) {
	var dials atomic.Int64
	live := make(chan *fakeConnection, 8)
	outage := 3

	c := New(Options{
		Dial: func(context.Context) (Connection, error) {
			if n := dials.Add(1); n > 1 && int(n) <= outage+1 {
				return nil, errors.New("connection refused")
			}
			f := &fakeConnection{}
			live <- f

			return f, nil
		},
		BaseDelay: 5 * time.Millisecond,
		MaxDelay:  20 * time.Millisecond,
	})

	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	again := c.Reconnected()
	(<-live).kill()

	awaitClose(t, again, "the supervisor gave up while the broker was down: a rolling restart of "+
		"RabbitMQ would permanently disconnect this pod")

	if got := dials.Load(); int(got) <= outage {
		t.Errorf("dials = %d, want more than %d: the failed attempts were not retried", got, outage)
	}
}

func TestATopologyThatCannotBeDeclaredFailsTheDial(t *testing.T) {
	refused := errors.New("channel refused")
	declared := false

	c := New(Options{
		Dial: func(context.Context) (Connection, error) {
			return &fakeConnection{chanErr: refused}, nil
		},
		Declare:   func(*amqp.Channel) error { declared = true; return nil },
		BaseDelay: time.Millisecond,
		MaxDelay:  time.Millisecond,
	})

	err := c.Start(context.Background())
	if !errors.Is(err, refused) {
		t.Fatalf("Start = %v, want it to carry %v", err, refused)
	}
	if declared {
		t.Error("Declare ran on a channel that was never opened")
	}
}

func TestChannelIsRefusedWhileThereIsNoConnection(t *testing.T) {
	c := New(Options{Dial: func(context.Context) (Connection, error) { return nil, nil }})

	if _, err := c.Channel(); !errors.Is(err, ErrNotConnected) {
		t.Errorf("Channel() error = %v, want %v: a publisher has to be told the broker is gone, "+
			"not handed a nil channel to dereference", err, ErrNotConnected)
	}
}

//go:build integration

package messaging_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/reqctx"
	"gin-boilerplate/internal/infra"
	. "gin-boilerplate/internal/messaging"

	amqp "github.com/rabbitmq/amqp091-go"
	tcrabbitmq "github.com/testcontainers/testcontainers-go/modules/rabbitmq"
)

const (
	brokerUser = "app"
	brokerPass = "s3cr3t/p@ss"
)

var (
	brokerHost, brokerPort string
	brokerContainer        *tcrabbitmq.RabbitMQContainer
)

// TestMain runs one broker for the whole file: a container per test would cost
// more than every assertion in here put together.
// rabbitReady replaces the module's own wait, which caps the broker's boot at 60 seconds. On a
// laptop with the other containers starting beside it, the Erlang VM alone can use most of that:
// one run hit the cap at 61 seconds with the ra systems still initialising. The log line waited
// for is unchanged; only the deadline moves. WithWaitStrategy would not do — it wraps the strategy
// in a ForAll with its own 60-second deadline, so both limits have to be raised together.
var rabbitReady = testcontainers.WithWaitStrategyAndDeadline(3*time.Minute,
	wait.ForLog(".*Server startup complete.*").AsRegexp().WithStartupTimeout(3*time.Minute))

func TestMain(m *testing.M) {
	ctx := context.Background()

	container, err := tcrabbitmq.Run(ctx, "rabbitmq:4.3.6-management-alpine",
		tcrabbitmq.WithAdminUsername(brokerUser),
		tcrabbitmq.WithAdminPassword(brokerPass),
		rabbitReady,
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start rabbitmq: %v\n", err)
		os.Exit(1)
	}

	code := 1
	func() {
		defer func() { _ = testcontainers.TerminateContainer(container) }()

		host, err := container.Host(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "container host: %v\n", err)

			return
		}
		port, err := container.MappedPort(ctx, "5672/tcp")
		if err != nil {
			fmt.Fprintf(os.Stderr, "container port: %v\n", err)

			return
		}
		brokerHost, brokerPort = host, port.Port()
		brokerContainer = container

		code = m.Run()
	}()

	os.Exit(code)
}

// brokerConfig names a queue and exchange per test so the cases cannot see each
// other's messages.
func brokerConfig(name string) config.RabbitConfig {
	return config.RabbitConfig{
		Enabled:            true,
		Host:               brokerHost,
		Port:               brokerPort,
		User:               brokerUser,
		Password:           config.Secret(brokerPass),
		Vhost:              "/",
		Exchange:           name + ".events",
		Queue:              name,
		Prefetch:           10,
		PublishTimeout:     5 * time.Second,
		ReconnectBaseDelay: 100 * time.Millisecond,
		ReconnectMaxDelay:  time.Second,
	}
}

func connected(t testing.TB, cfg config.RabbitConfig) *Conn {
	t.Helper()

	c := New(Options{
		Dial: func(ctx context.Context) (Connection, error) {
			return infra.NewRabbit(ctx, cfg)
		},
		Declare:   Topology(cfg),
		BaseDelay: cfg.ReconnectBaseDelay,
		MaxDelay:  cfg.ReconnectMaxDelay,
	})
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("connect to the broker: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	return c
}

func consuming(t *testing.T, c *Conn, cfg config.RabbitConfig, handlers map[string]Handler) *consumeResults {
	t.Helper()

	rec := &consumeResults{}
	consumer := NewConsumer(ConsumerOptions{
		Conn:           c,
		Queue:          cfg.Queue,
		Prefetch:       cfg.Prefetch,
		Handlers:       handlers,
		HandlerTimeout: 5 * time.Second,
		Recorder:       rec,
	})
	consumer.Start(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := consumer.Stop(ctx); err != nil {
			t.Errorf("stop consumer: %v", err)
		}
	})

	return rec
}

const retryDelay = 300 * time.Millisecond

// consumingWithRetry wires the consumer the way modules.go does, with the
// publisher as its Republisher and a delay short enough to wait out in a test.
func consumingWithRetry(t *testing.T, c *Conn, cfg config.RabbitConfig, maxAttempts int, handlers map[string]Handler) *consumeResults {
	t.Helper()

	retryExchange, _ := RetryName(cfg)

	rec := &consumeResults{}
	consumer := NewConsumer(ConsumerOptions{
		Conn:           c,
		Queue:          cfg.Queue,
		Prefetch:       cfg.Prefetch,
		Handlers:       handlers,
		HandlerTimeout: 5 * time.Second,
		Recorder:       rec,
		Republisher:    NewPublisher(c, cfg.Exchange, cfg.PublishTimeout, nil),
		RetryExchange:  retryExchange,
		MaxAttempt:     maxAttempts,
		RetryDelay:     retryDelay,
	})
	consumer.Start(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := consumer.Stop(ctx); err != nil {
			t.Errorf("stop consumer: %v", err)
		}
	})

	return rec
}

// deadLettered waits for one message on the test's DLQ and returns it.
func deadLettered(t *testing.T, conn *Conn, cfg config.RabbitConfig, why string) amqp.Delivery {
	t.Helper()

	_, deadQueue := DeadLetterName(cfg)

	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("open a channel to read the dead-letter queue: %v", err)
	}
	defer func() { _ = ch.Close() }()

	var got amqp.Delivery
	waitFor(t, why, func() bool {
		msg, ok, err := ch.Get(deadQueue, true)
		if err != nil {
			t.Fatalf("read %s: %v", deadQueue, err)
		}
		if ok {
			got = msg
		}

		return ok
	})

	return got
}

// waitFor polls until done reports true, so a test never depends on how quickly
// the broker rounds a message trip.
func waitFor(t *testing.T, why string, done func() bool) {
	t.Helper()

	waitUpTo(t, 10*time.Second, why, done)
}

func waitUpTo(t *testing.T, limit time.Duration, why string, done func() bool) {
	t.Helper()

	deadline := time.After(limit)
	for {
		if done() {
			return
		}
		select {
		case <-deadline:
			t.Fatal(why)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestAPublishedMessageReachesItsHandler(t *testing.T) {
	cfg := brokerConfig("delivered")
	conn := connected(t, cfg)

	type received struct {
		message   Message
		requestID string
	}
	got := make(chan received, 1)

	consuming(t, conn, cfg, map[string]Handler{
		"order.created": func(ctx context.Context, m Message) error {
			got <- received{message: m, requestID: reqctx.RequestID(ctx)}

			return nil
		},
	})

	ctx := reqctx.WithRequestID(context.Background(), "req-integration")
	publisher := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)

	if err := publisher.Publish(ctx, "order.created", map[string]string{"id": "42"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	select {
	case r := <-got:
		if string(r.message.Body) != `{"id":"42"}` {
			t.Errorf("body = %s", r.message.Body)
		}
		if r.message.RoutingKey != "order.created" {
			t.Errorf("routing key = %q", r.message.RoutingKey)
		}
		if r.message.MessageID == "" {
			t.Error("no message id: nothing in the logs identifies this message across services")
		}
		if r.requestID != "req-integration" {
			t.Errorf("request id in the handler = %q, want %q: the header survives the broker "+
				"only if inject and extract agree on the key", r.requestID, "req-integration")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the message never arrived")
	}
}

func TestAFailedHandlerLandsInTheDeadLetterQueue(t *testing.T) {
	cfg := brokerConfig("poison")
	conn := connected(t, cfg)

	rec := consuming(t, conn, cfg, map[string]Handler{
		"order.created": func(context.Context, Message) error {
			return fmt.Errorf("handler refuses this one")
		},
	})

	publisher := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)
	if err := publisher.Publish(context.Background(), "order.created", map[string]string{"id": "1"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	_, deadQueue := DeadLetterName(cfg)

	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("open a channel to read the dead-letter queue: %v", err)
	}
	defer func() { _ = ch.Close() }()

	var found bool
	waitFor(t, "the rejected message never reached the dead-letter queue: x-dead-letter-exchange "+
		"is declared on the work queue, and a queue cannot be redeclared with different arguments "+
		"once it exists", func() bool {
		msg, ok, err := ch.Get(deadQueue, true)
		if err != nil {
			t.Fatalf("read %s: %v", deadQueue, err)
		}
		if ok {
			found = string(msg.Body) == `{"id":"1"}`
		}

		return ok
	})

	if !found {
		t.Error("the dead-lettered message did not carry the original body")
	}
	if results := rec.snapshot(); len(results) == 0 || results[0] != ResultRejected {
		t.Errorf("results = %v, want %q first", results, ResultRejected)
	}
}

func TestARoutingKeyNobodyBoundIsReportedUnroutable(t *testing.T) {
	cfg := brokerConfig("unbound")
	conn := connected(t, cfg)

	// An exchange of its own, with nothing bound to it: the work queue binds "#"
	// and would otherwise catch every routing key there is.
	lonely := cfg.Exchange + ".lonely"

	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("open a channel: %v", err)
	}
	if err := ch.ExchangeDeclare(lonely, amqp.ExchangeTopic, true, false, false, false, nil); err != nil {
		t.Fatalf("declare %s: %v", lonely, err)
	}
	_ = ch.Close()

	rec := &recordedResults{}
	publisher := NewPublisher(conn, lonely, cfg.PublishTimeout, rec)

	err = publisher.Publish(context.Background(), "order.created", map[string]string{"id": "1"})
	if err == nil {
		t.Fatal("Publish() = nil for a routing key no queue is bound to: the broker acknowledges " +
			"the message and drops it, so without mandatory this loss is invisible")
	}
	rec.only(t, ResultUnroutable)
}

func TestStopFinishesTheMessageInFlight(t *testing.T) {
	cfg := brokerConfig("draining")
	conn := connected(t, cfg)

	started := make(chan struct{})
	finished := make(chan struct{})

	rec := &consumeResults{}
	consumer := NewConsumer(ConsumerOptions{
		Conn:           conn,
		Queue:          cfg.Queue,
		Prefetch:       cfg.Prefetch,
		HandlerTimeout: 5 * time.Second,
		Recorder:       rec,
		Handlers: map[string]Handler{
			"order.created": func(context.Context, Message) error {
				close(started)
				time.Sleep(300 * time.Millisecond)
				close(finished)

				return nil
			},
		},
	})
	consumer.Start(context.Background())

	publisher := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)
	if err := publisher.Publish(context.Background(), "order.created", map[string]string{"id": "1"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the handler never ran")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stopped := time.Now()
	if err := consumer.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v: the consume loop has to return when stop is closed, or shutdown "+
			"spins until the timeout", err)
	}

	select {
	case <-finished:
	default:
		t.Error("Stop returned before the handler finished: the message is left unacknowledged " +
			"and the connection closes underneath it")
	}
	if elapsed := time.Since(stopped); elapsed > 3*time.Second {
		t.Errorf("Stop took %v for a handler that needed 300ms", elapsed)
	}
	if results := rec.snapshot(); len(results) != 1 || results[0] != ResultHandled {
		t.Errorf("results = %v, want one %q", results, ResultHandled)
	}
}

func TestTheTopologyComesBackAfterTheBrokerRestarts(t *testing.T) {
	ctx := context.Background()
	cfg := brokerConfig("restarted")

	// The dial reads the config on every attempt, so a container that comes back
	// on a different host port is followed rather than dialled forever.
	var mu sync.Mutex
	live := cfg
	address := func() config.RabbitConfig {
		mu.Lock()
		defer mu.Unlock()

		return live
	}

	conn := New(Options{
		Dial: func(ctx context.Context) (Connection, error) {
			return infra.NewRabbit(ctx, address())
		},
		Declare:   Topology(cfg),
		BaseDelay: 100 * time.Millisecond,
		MaxDelay:  time.Second,
	})
	if err := conn.Start(ctx); err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	delivered := make(chan Message, 2)
	consuming(t, conn, cfg, map[string]Handler{
		"order.created": func(_ context.Context, m Message) error {
			delivered <- m

			return nil
		},
	})

	publisher := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)
	if err := publisher.Publish(ctx, "order.created", map[string]string{"id": "before"}); err != nil {
		t.Fatalf("publish before the restart: %v", err)
	}
	select {
	case <-delivered:
	case <-time.After(10 * time.Second):
		t.Fatal("the first message never arrived")
	}

	timeout := 30 * time.Second
	if err := brokerContainer.Stop(ctx, &timeout); err != nil {
		t.Fatalf("stop the broker: %v", err)
	}
	if err := brokerContainer.Start(ctx); err != nil {
		t.Fatalf("start the broker: %v", err)
	}

	port, err := brokerContainer.MappedPort(ctx, "5672/tcp")
	if err != nil {
		t.Fatalf("port after restart: %v", err)
	}
	t.Logf("mapped port before=%s after=%s", brokerPort, port.Port())
	mu.Lock()
	live.Port = port.Port()
	mu.Unlock()
	brokerPort = port.Port()

	waitUpTo(t, 90*time.Second, "the supervisor never reconnected: a broker restart would take "+
		"the pod out of rotation permanently", conn.Live)

	if err := publisher.Publish(ctx, "order.created", map[string]string{"id": "after"}); err != nil {
		t.Fatalf("publish after the restart: %v: a broker that came back with an empty definition "+
			"needs its exchanges and queues declared again, which is what Declare on every dial is for", err)
	}

	select {
	case m := <-delivered:
		if string(m.Body) != `{"id":"after"}` {
			t.Errorf("body = %s", m.Body)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the message published after the restart never reached the handler: the consumer " +
			"resubscribes on the new connection, or it consumes nothing for the rest of the process")
	}
}

func TestAFailureIsRetriedAfterTheDelayAndThenHandled(t *testing.T) {
	cfg := brokerConfig("retried")
	conn := connected(t, cfg)

	type attempt struct {
		message   Message
		requestID string
		at        time.Time
	}
	var mu sync.Mutex
	var attempts []attempt

	rec := consumingWithRetry(t, conn, cfg, 3, map[string]Handler{
		"order.created": func(ctx context.Context, m Message) error {
			mu.Lock()
			defer mu.Unlock()

			attempts = append(attempts, attempt{message: m, requestID: reqctx.RequestID(ctx), at: time.Now()})
			if len(attempts) == 1 {
				return errors.New("db unavailable")
			}

			return nil
		},
	})

	ctx := reqctx.WithRequestID(context.Background(), "req-retry")
	publisher := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)
	if err := publisher.Publish(ctx, "order.created", map[string]string{"id": "7"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	waitFor(t, "the message never came back from the retry queue: its x-dead-letter-exchange has "+
		"to point at the main exchange, and the copy needs an expiration or it waits forever", func() bool {
		results := rec.snapshot()

		return len(results) == 2
	})

	if results := rec.snapshot(); results[0] != ResultRetried || results[1] != ResultHandled {
		t.Errorf("results = %v, want [%s %s]", results, ResultRetried, ResultHandled)
	}

	mu.Lock()
	defer mu.Unlock()

	first, second := attempts[0], attempts[1]
	if first.message.Attempt != 1 || second.message.Attempt != 2 {
		t.Errorf("attempts = %d then %d, want 1 then 2: the header has to survive the broker as "+
			"the same type it was written as", first.message.Attempt, second.message.Attempt)
	}
	if gap := second.at.Sub(first.at); gap < retryDelay {
		t.Errorf("second attempt came %v after the first, want at least %v: the copy skipped the "+
			"delay queue", gap, retryDelay)
	}
	if second.message.MessageID != first.message.MessageID {
		t.Errorf("message id changed from %q to %q: idempotent handlers key on it",
			first.message.MessageID, second.message.MessageID)
	}
	if second.message.RoutingKey != "order.created" || string(second.message.Body) != `{"id":"7"}` {
		t.Errorf("retry arrived as %q %s", second.message.RoutingKey, second.message.Body)
	}
	if second.requestID != "req-retry" {
		t.Errorf("request id on the retry = %q, want %q: the headers have to travel with the copy",
			second.requestID, "req-retry")
	}
}

func TestAMessageThatNeverSucceedsReachesTheDLQAfterItsLastAttempt(t *testing.T) {
	cfg := brokerConfig("exhausted")
	conn := connected(t, cfg)

	var mu sync.Mutex
	var seen []int

	rec := consumingWithRetry(t, conn, cfg, 3, map[string]Handler{
		"order.created": func(_ context.Context, m Message) error {
			mu.Lock()
			defer mu.Unlock()

			seen = append(seen, m.Attempt)

			return errors.New("still down")
		},
	})

	publisher := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)
	if err := publisher.Publish(context.Background(), "order.created", map[string]string{"id": "9"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	msg := deadLettered(t, conn, cfg, "the message never reached the dead-letter queue: if the "+
		"attempt header is not read back, every delivery looks like the first and it circles forever")

	if got := msg.Headers[AttemptHeader]; got != int32(3) {
		t.Errorf("%s on the dead-lettered copy = %#v, want int32(3)", AttemptHeader, got)
	}
	if string(msg.Body) != `{"id":"9"}` {
		t.Errorf("body = %s", msg.Body)
	}

	mu.Lock()
	attempts := append([]int(nil), seen...)
	mu.Unlock()
	if len(attempts) != 3 || attempts[0] != 1 || attempts[1] != 2 || attempts[2] != 3 {
		t.Errorf("handler saw attempts %v, want [1 2 3]", attempts)
	}

	results := rec.snapshot()
	want := []string{ResultRetried, ResultRetried, ResultRejected}
	if fmt.Sprint(results) != fmt.Sprint(want) {
		t.Errorf("results = %v, want %v: MessagingDeadLettering counts only the last one", results, want)
	}
}

func TestAPermanentFailureReachesTheDLQWithoutWaiting(t *testing.T) {
	cfg := brokerConfig("permanent")
	conn := connected(t, cfg)

	var mu sync.Mutex
	calls := 0

	consumingWithRetry(t, conn, cfg, 3, map[string]Handler{
		"order.created": func(context.Context, Message) error {
			mu.Lock()
			defer mu.Unlock()

			calls++

			return fmt.Errorf("%w: %w", ErrPermanent, errors.New("bad json"))
		},
	})

	publisher := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)
	if err := publisher.Publish(context.Background(), "order.created", map[string]string{"id": "1"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	msg := deadLettered(t, conn, cfg, "a permanent failure never reached the dead-letter queue")

	if _, retried := msg.Headers[AttemptHeader]; retried {
		t.Errorf("the dead-lettered copy carries %s = %v: it went through the retry queue first",
			AttemptHeader, msg.Headers[AttemptHeader])
	}

	// Long enough for a wrongly retried copy to come back.
	time.Sleep(3 * retryDelay)

	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Errorf("handler ran %d times, want 1", calls)
	}
}

func TestABrokerFromBeforeRetryExistedAcceptsTheNewTopology(t *testing.T) {
	cfg := brokerConfig("upgraded")
	deadExchange, deadQueue := DeadLetterName(cfg)

	// Declare exactly what the topology looked like before the retry pair existed.
	old := New(Options{
		Dial: func(ctx context.Context) (Connection, error) {
			return infra.NewRabbit(ctx, cfg)
		},
		Declare: func(ch *amqp.Channel) error {
			if err := ch.ExchangeDeclare(deadExchange, amqp.ExchangeFanout, true, false, false, false, nil); err != nil {
				return err
			}
			if _, err := ch.QueueDeclare(deadQueue, true, false, false, false, nil); err != nil {
				return err
			}
			if err := ch.QueueBind(deadQueue, "", deadExchange, false, nil); err != nil {
				return err
			}
			if err := ch.ExchangeDeclare(cfg.Exchange, amqp.ExchangeTopic, true, false, false, false, nil); err != nil {
				return err
			}
			if _, err := ch.QueueDeclare(cfg.Queue, true, false, false, false, amqp.Table{
				"x-dead-letter-exchange": deadExchange,
			}); err != nil {
				return err
			}

			return ch.QueueBind(cfg.Queue, "#", cfg.Exchange, false, nil)
		},
		BaseDelay: cfg.ReconnectBaseDelay,
		MaxDelay:  cfg.ReconnectMaxDelay,
	})
	if err := old.Start(context.Background()); err != nil {
		t.Fatalf("declare the old topology: %v", err)
	}
	_ = old.Close()

	// connected fails the test if Topology gets a 406 on the queue that already exists.
	conn := connected(t, cfg)

	_, retryQueue := RetryName(cfg)
	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("open a channel: %v", err)
	}
	defer func() { _ = ch.Close() }()

	if _, err := ch.QueueDeclarePassive(retryQueue, true, false, false, false, amqp.Table{
		"x-dead-letter-exchange": cfg.Exchange,
	}); err != nil {
		t.Errorf("%s is missing after the upgrade: %v", retryQueue, err)
	}
}

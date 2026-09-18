//go:build integration

package messaging_test

import (
	"context"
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

	container, err := tcrabbitmq.Run(ctx, "rabbitmq:4.1-alpine",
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
	if len(rec.results) == 0 || rec.results[0] != ResultRejected {
		t.Errorf("results = %v, want %q first", rec.results, ResultRejected)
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
	if len(rec.results) != 1 || rec.results[0] != ResultHandled {
		t.Errorf("results = %v, want one %q", rec.results, ResultHandled)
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

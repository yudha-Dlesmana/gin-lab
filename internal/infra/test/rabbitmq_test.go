package infra_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"gin-boilerplate/internal/config"

	. "gin-boilerplate/internal/infra"
)

const brokerPassword = "p@ss/word"

// refusedBroker points at a port nothing listens on, so every dial fails at
// once and no test here needs a broker.
func refusedBroker() config.RabbitConfig {
	return config.RabbitConfig{
		Enabled:  true,
		Host:     "127.0.0.1",
		Port:     "1",
		User:     "app",
		Password: config.Secret(brokerPassword),
		Vhost:    "/",
		Exchange: "events",
		Queue:    "gin-boilerplate",
	}
}

func TestTheDialErrorNeverCarriesThePassword(t *testing.T) {
	_, err := NewRabbit(context.Background(), refusedBroker())
	if err == nil {
		t.Fatal("NewRabbit succeeded against a refused port")
	}

	for _, leaked := range []string{brokerPassword, "p%40ss%2Fword", "p%40ss%2fword"} {
		if strings.Contains(err.Error(), leaked) {
			t.Errorf("error = %q, leaks %q: the AMQP URI carries the password, so a dial error "+
				"that quotes the URI publishes the broker credentials into the logs",
				err, leaked)
		}
	}
}

func TestTheDialErrorNamesTheBroker(t *testing.T) {
	_, err := NewRabbit(context.Background(), refusedBroker())
	if err == nil {
		t.Fatal("NewRabbit succeeded against a refused port")
	}
	if !strings.Contains(err.Error(), "127.0.0.1:1") {
		t.Errorf("error = %q, want it to name the address: without it an operator cannot tell "+
			"which broker refused them", err)
	}
}

func TestAPortThatIsNotANumberIsRejectedBeforeAnyDial(t *testing.T) {
	c := refusedBroker()
	c.Port = "amqp"

	_, err := NewRabbit(context.Background(), c)
	if err == nil {
		t.Fatal("NewRabbit accepted a non-numeric port")
	}
	if !strings.Contains(err.Error(), "amqp") {
		t.Errorf("error = %q, want it to quote the offending port", err)
	}
}

func TestACancelledContextStopsTheDial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c := refusedBroker()
	// A host that black-holes packets: without the context the dial would sit
	// here until the handshake deadline.
	c.Host = "192.0.2.1"
	c.Port = "5672"

	done := make(chan error, 1)
	go func() { _, err := NewRabbit(ctx, c); done <- err }()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("NewRabbit succeeded with a cancelled context")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("NewRabbit ignored the cancelled context: amqp091's own dialler takes a fixed " +
			"timeout and no context, which is the reason Config.Dial is replaced at all")
	}
}

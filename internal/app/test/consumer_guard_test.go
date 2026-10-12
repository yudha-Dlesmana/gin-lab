package app_test

import (
	"context"
	"testing"

	. "gin-boilerplate/internal/app"
	"gin-boilerplate/internal/messaging"
)

func oneHandler() map[string]messaging.Handler {
	return map[string]messaging.Handler{
		"thing.created": func(context.Context, messaging.Message) error { return nil },
	}
}

func TestNoConsumerWithoutABroker(t *testing.T) {
	if NewConsumer(NewConnections(ConnSpec{}), oneHandler()) != nil {
		t.Error("a consumer was built without a broker: Start would dereference a nil " +
			"connection on its first channel")
	}
}

func TestNoConsumerWithNothingToHandle(t *testing.T) {
	c := NewConnections(ConnSpec{Rabbit: messaging.New(messaging.Options{})})

	for name, handlers := range map[string]map[string]messaging.Handler{
		"nil":   nil,
		"empty": {},
	} {
		if NewConsumer(c, handlers) != nil {
			t.Errorf("%s handler map: a consumer was built anyway. The queue is bound to every "+
				"routing key, so it would subscribe and dead-letter each message as unhandled — "+
				"which is what a service scaffolded without the example would do on boot", name)
		}
	}
}

func TestAConsumerIsBuiltForABrokerWithHandlers(t *testing.T) {
	c := NewConnections(ConnSpec{Rabbit: messaging.New(messaging.Options{})})

	if NewConsumer(c, oneHandler()) == nil {
		t.Error("no consumer with a broker and a handler: the events would sit in the queue " +
			"with nobody to handle them")
	}
}

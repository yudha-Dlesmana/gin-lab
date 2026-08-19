package health

import (
	"context"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestTheBrokerCheckReportsUnderItsOwnName(t *testing.T) {
	if got := NewRabbitChecker(nil).Name(); got != "rabbitmq" {
		t.Errorf("Name() = %q, want %q: the name is what the /health/ready body and every "+
			"dashboard key off", got, "rabbitmq")
	}
}

func TestAMissingBrokerConnectionIsDown(t *testing.T) {
	if err := NewRabbitChecker(nil).Ping(context.Background()); err == nil {
		t.Error("Ping() = nil for a nil connection: a checker built before the broker was " +
			"reachable would report the pod ready while nothing can publish")
	}
}

func TestALiveBrokerConnectionIsUp(t *testing.T) {
	if err := NewRabbitChecker(&amqp.Connection{}).Ping(context.Background()); err != nil {
		t.Errorf("Ping() = %v for an open connection", err)
	}
}

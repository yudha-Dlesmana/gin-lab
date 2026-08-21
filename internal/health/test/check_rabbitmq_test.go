package health_test

import (
	"context"
	"testing"

	. "gin-boilerplate/internal/health"
)

type fakeBroker bool

func (f fakeBroker) Live() bool { return bool(f) }

func TestTheBrokerCheckReportsUnderItsOwnName(t *testing.T) {
	if got := NewRabbitChecker(nil).Name(); got != "rabbitmq" {
		t.Errorf("Name() = %q, want %q: the name is what the /health/ready body and every "+
			"dashboard key off", got, "rabbitmq")
	}
}

func TestAMissingBrokerIsDown(t *testing.T) {
	if err := NewRabbitChecker(nil).Ping(context.Background()); err == nil {
		t.Error("Ping() = nil for a nil broker: a checker built before the connection existed " +
			"would report the pod ready while nothing can publish")
	}
}

func TestABrokerBetweenConnectionsIsDown(t *testing.T) {
	if err := NewRabbitChecker(fakeBroker(false)).Ping(context.Background()); err == nil {
		t.Error("Ping() = nil while the supervisor is still reconnecting: readiness is the only " +
			"thing that can take this pod out of rotation until the broker is back")
	}
}

func TestALiveBrokerIsUp(t *testing.T) {
	if err := NewRabbitChecker(fakeBroker(true)).Ping(context.Background()); err != nil {
		t.Errorf("Ping() = %v for a live broker: readiness would never recover after the first "+
			"reconnect", err)
	}
}

package health

import (
	"context"
	"errors"
)

var errRabbitClosed = errors.New("rabbitmq connection is closed")

type Broker interface {
	Live() bool
}

type RabbitChecker struct {
	broker Broker
}

func NewRabbitChecker(b Broker) *RabbitChecker {
	return &RabbitChecker{broker: b}
}

func (r *RabbitChecker) Name() string {
	return "rabbitmq"
}

func (r *RabbitChecker) Ping(context.Context) error {
	if r.broker == nil || !r.broker.Live() {
		return errRabbitClosed
	}

	return nil
}

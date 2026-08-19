package health

import (
	"context"
	"errors"

	amqp "github.com/rabbitmq/amqp091-go"
)

var errRabbitClosed = errors.New("rabbitmq connection is closed")

type RabbitChecker struct {
	conn *amqp.Connection
}

func NewRabbitChecker(conn *amqp.Connection) *RabbitChecker {
	return &RabbitChecker{conn: conn}
}

func (r *RabbitChecker) Name() string {
	return "rabbitmq"
}

func (r *RabbitChecker) Ping(context.Context) error {
	if r.conn == nil || r.conn.IsClosed() {
		return errRabbitClosed
	}

	return nil
}

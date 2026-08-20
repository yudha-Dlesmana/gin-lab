package infra

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"gin-boilerplate/internal/config"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	rabbitHeartbeat = 10 * time.Second
	rabbitHandshake = 10 * time.Second
)

func NewRabbit(ctx context.Context, c config.RabbitConfig) (*amqp.Connection, error) {
	port, err := strconv.Atoi(c.Port)
	if err != nil {
		return nil, fmt.Errorf("rabbitmq port %q: %w", c.Port, err)
	}

	uri := amqp.URI{
		Scheme:   "amqp",
		Host:     c.Host,
		Port:     port,
		Username: c.User,
		Password: c.Password.Reveal(),
		Vhost:    c.Vhost,
	}

	conn, err := amqp.DialConfig(uri.String(), amqp.Config{
		Heartbeat: rabbitHeartbeat,
		Dial:      dialRabbit(ctx),
	})
	if err != nil {
		return nil, fmt.Errorf("dial rabbitmq %s: %w", net.JoinHostPort(c.Host, c.Port), err)
	}
	if err := probeChannel(conn); err != nil {
		_ = conn.Close()

		return nil, err
	}

	return conn, nil
}

func dialRabbit(ctx context.Context) func(network, addr string) (net.Conn, error) {
	return func(network, addr string) (net.Conn, error) {
		var d net.Dialer

		conn, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		if err := conn.SetDeadline(time.Now().Add(rabbitHandshake)); err != nil {
			_ = conn.Close()

			return nil, err
		}
		return conn, nil
	}
}

func probeChannel(conn *amqp.Connection) error {
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open rabbitmq channel: %w", err)
	}
	if err := ch.Close(); err != nil {
		return fmt.Errorf("close rabbitmq probe channel: %w", err)
	}

	return nil
}

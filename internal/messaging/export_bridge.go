//go:build testbridge

package messaging

import (
	"context"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

func Inject(ctx context.Context, table amqp.Table) amqp.Table { return inject(ctx, table) }

func Extract(ctx context.Context, table amqp.Table) context.Context { return extract(ctx, table) }

func Stale(generation <-chan struct{}) bool { return stale(generation) }

func (c *Consumer) Handle(ctx context.Context, d amqp.Delivery) { c.handle(ctx, d) }

func (c *Consumer) Finished() <-chan struct{} { return c.finished }

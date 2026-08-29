package messaging

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"

	amqp "github.com/rabbitmq/amqp091-go"
)

type headers amqp.Table

var _ propagation.TextMapCarrier = headers{}

func (h headers) Get(key string) string {
	v, ok := h[key].(string)
	if !ok {
		return ""
	}

	return v
}

func (h headers) Set(key string, value string) {
	h[key] = value
}

func (h headers) Keys() []string {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}

	return keys
}

func inject(ctx context.Context, table amqp.Table) amqp.Table {
	if table == nil {
		table = amqp.Table{}
	}
	otel.GetTextMapPropagator().Inject(ctx, headers(table))

	if id := reqctx.RequestID(ctx); id != "" {
		table[middleware.HeaderRequestID] = id
	}

	return table
}

func extract(ctx context.Context, table amqp.Table) context.Context {
	ctx = otel.GetTextMapPropagator().Extract(ctx, headers(table))

	if id, ok := table[middleware.HeaderRequestID].(string); ok && id != "" {
		ctx = reqctx.WithRequestID(ctx, id)
	}

	return ctx
}

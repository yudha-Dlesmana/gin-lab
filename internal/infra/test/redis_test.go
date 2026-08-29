package infra_test

import (
	"context"
	"testing"

	"github.com/redis/go-redis/extra/redisotel/v9"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	. "gin-boilerplate/internal/infra"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

const dbStatementKey = "db.statement"

type discardRedisLogs struct{}

func (discardRedisLogs) Printf(context.Context, string, ...any) {}

func recordedRedisSpan(t *testing.T) sdktrace.ReadOnlySpan {
	t.Helper()

	redis.SetLogger(discardRedisLogs{})

	rec := tracetest.NewSpanRecorder()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	client := redis.NewClient(&redis.Options{
		Addr:       "127.0.0.1:1",
		MaxRetries: -1,
	})
	t.Cleanup(func() { _ = client.Close() })

	if err := redisotel.InstrumentTracing(client, RedisTracingOptions...); err != nil {
		t.Fatalf("instrument: %v", err)
	}

	_ = client.Get(context.Background(), "gin-boilerplate:example:secret-key").Err()

	spans := rec.Ended()
	for _, s := range spans {
		if s.Name() == "get" {
			return s
		}
	}

	t.Fatalf("no span named %q among %d recorded spans", "get", len(spans))

	return nil
}

func TestRedisSpansCarryNoStatement(t *testing.T) {
	span := recordedRedisSpan(t)

	for _, attr := range span.Attributes() {
		if string(attr.Key) == dbStatementKey {
			t.Errorf("db.statement = %q: the key and everything cached under it reach "+
				"the collector", attr.Value.AsString())
		}
	}
}

func TestRedisSpansStillNameTheCommand(t *testing.T) {
	span := recordedRedisSpan(t)

	if span.Name() != "get" {
		t.Errorf("span name = %q, want the command name", span.Name())
	}
}

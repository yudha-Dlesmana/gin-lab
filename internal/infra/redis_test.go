package infra

import (
	"context"
	"testing"

	"github.com/redis/go-redis/extra/redisotel/v9"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// The attribute name as it reaches a collector, not semconv.DBStatementKey.
// redisotel builds it from its own pinned semconv (v1.24.0 today), so importing
// a version here would tie this test to a dependency's internal choice and let
// a bump silently stop asserting anything.
const dbStatementKey = "db.statement"

// discardRedisLogs satisfies go-redis's internal Logging interface structurally,
// which is the only way to reach it: the interface itself lives in an internal
// package and cannot be imported here.
type discardRedisLogs struct{}

func (discardRedisLogs) Printf(context.Context, string, ...any) {}

// A command against a closed port still produces a span — the hook wraps the
// call, not its success — so the attributes this package asks for can be read
// without a live Redis.
//
// The options come from redisTracingOptions rather than being rebuilt here.
// Rebuilding them would only prove redisotel honours the flag, which is its own
// test's job; what matters is that this package asks for it.
func recordedRedisSpan(t *testing.T) sdktrace.ReadOnlySpan {
	t.Helper()

	// go-redis writes pool failures through a package-level logger of its own,
	// and the dial is meant to fail here — the line is noise that reads like a
	// broken test. Not restored afterwards: SetLogger takes an interface from
	// go-redis's internal package, so the previous value cannot be named, let
	// alone read back. Nothing else in this package logs through it.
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

	if err := redisotel.InstrumentTracing(client, redisTracingOptions...); err != nil {
		t.Fatalf("instrument: %v", err)
	}

	// The error is the point of using a dead port, so it is deliberately unread.
	_ = client.Get(context.Background(), "gin-boilerplate:example:secret-key").Err()

	spans := rec.Ended()
	for _, s := range spans {
		if s.Name() == "get" {
			return s
		}
	}

	// redis.dial arrives too, parentless, from the pool's own context — hence
	// picking the span out by name rather than taking the first one recorded.
	t.Fatalf("no span named %q among %d recorded spans", "get", len(spans))

	return nil
}

// db.statement carried the whole cached payload: a trace read
// set gin-boilerplate:example:<id> {"ID":…,"Username":…}. Harmless for this
// module and not for the next one, and retention at the collector is not this
// application's to decide.
func TestRedisSpansCarryNoStatement(t *testing.T) {
	span := recordedRedisSpan(t)

	for _, attr := range span.Attributes() {
		if string(attr.Key) == dbStatementKey {
			t.Errorf("db.statement = %q: the key and everything cached under it reach "+
				"the collector", attr.Value.AsString())
		}
	}
}

// The other half of the same decision, and the reason it costs little.
// dbStmtEnabled guards the whole attribute — there is no keeping the key and
// dropping the value — but the span name is cmd.FullName() and does not depend
// on it. A trace still says which command ran; what it stops saying is on which
// key. Without this, turning the statement off would be trading a payload leak
// for blindness.
func TestRedisSpansStillNameTheCommand(t *testing.T) {
	span := recordedRedisSpan(t)

	if span.Name() != "get" {
		t.Errorf("span name = %q, want the command name", span.Name())
	}
}

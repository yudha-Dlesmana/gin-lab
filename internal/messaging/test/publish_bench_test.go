//go:build integration

package messaging_test

import (
	"context"
	"testing"

	. "gin-boilerplate/internal/messaging"
)

// These two benchmarks answer one question the source cannot: how long a single
// publish-and-confirm round trip actually takes, and therefore how much the
// publisher's mutex costs. Publish holds that mutex across
// PublishWithDeferredConfirm and WaitContext, so concurrent callers queue behind
// a network round trip rather than behind a memory write.
//
// Read them together. If ns/op is roughly the same in both, the publisher is
// serial and its ceiling is one round trip per pod: 1e9 / ns per second. If the
// parallel figure drops as cores are added, the assumption above is wrong and
// the mutex is not the limit.
//
//	go test -tags integration -run '^$' -bench 'BenchmarkPublish' -benchtime 200x ./internal/messaging/
//
// -benchtime keeps the run bounded: nothing consumes this queue, so every
// iteration leaves a message behind in the container.
//
// The number is a floor, not a production figure. A broker on loopback in a
// local container has a round trip nothing in a real cluster will match.

func BenchmarkPublishSerial(b *testing.B) {
	cfg := brokerConfig("benchserial")
	conn := connected(b, cfg)

	pub := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)
	b.Cleanup(func() { _ = pub.Close() })

	ctx := context.Background()
	payload := map[string]string{"id": "bench"}

	for b.Loop() {
		if err := pub.Publish(ctx, "bench.event", payload); err != nil {
			b.Fatalf("publish: %v", err)
		}
	}
}

func BenchmarkPublishParallel(b *testing.B) {
	cfg := brokerConfig("benchparallel")
	conn := connected(b, cfg)

	pub := NewPublisher(conn, cfg.Exchange, cfg.PublishTimeout, nil)
	b.Cleanup(func() { _ = pub.Close() })

	ctx := context.Background()
	payload := map[string]string{"id": "bench"}

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			// Errorf, not Fatalf: FailNow may only be called from the goroutine
			// running the benchmark, and RunParallel bodies are not it.
			if err := pub.Publish(ctx, "bench.event", payload); err != nil {
				b.Errorf("publish: %v", err)

				return
			}
		}
	})
}

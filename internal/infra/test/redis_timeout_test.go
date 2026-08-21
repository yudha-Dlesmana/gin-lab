package infra_test

import (
	"context"
	"net"
	"testing"
	"time"

	"gin-boilerplate/internal/config"

	. "gin-boilerplate/internal/infra"
)

// go-redis defaults ReadTimeout to 5s (options.go, v9.22.0). A hung Redis is bounded by that and
// by nothing else: measured 2026-08-17, a 150ms context around the call still took the full 5s,
// because the socket deadline comes from the client option rather than the context. So the only
// thing that proves REDIS_READ_TIMEOUT is wired is how long a hung server is allowed to hold us.
const defaultReadTimeout = 5 * time.Second

// A listener that completes the TCP handshake and then never answers, which is what a Redis under
// memory pressure or a half-open path looks like — unlike a refused port, which fails fast.
func hungServer(t *testing.T) (host, port string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		var held []net.Conn
		defer func() {
			for _, c := range held {
				_ = c.Close()
			}
		}()

		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			held = append(held, conn)
		}
	}()

	host, port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split %q: %v", ln.Addr(), err)
	}

	return host, port
}

func TestAHungRedisIsBoundedByTheConfiguredReadTimeout(t *testing.T) {
	host, port := hungServer(t)

	const readTimeout = 150 * time.Millisecond

	start := time.Now()
	_, err := NewRedis(context.Background(), config.RedisConfig{
		Host:         host,
		Port:         port,
		DialTimeout:  2 * time.Second,
		ReadTimeout:  readTimeout,
		WriteTimeout: readTimeout,
		PoolSize:     1,
	})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("NewRedis succeeded against a server that never answers")
	}

	if elapsed >= defaultReadTimeout {
		t.Errorf("the startup ping took %v with REDIS_READ_TIMEOUT=%v: that is the library "+
			"default of %v, so the configured value never reached the client. Every command "+
			"then holds for five seconds against a hung Redis, and because the rate limiter runs "+
			"on each request, the whole service slows to seconds while failing open exactly as "+
			"designed — one Warn in the log and nothing else",
			elapsed.Round(10*time.Millisecond), readTimeout, defaultReadTimeout)
	}
}

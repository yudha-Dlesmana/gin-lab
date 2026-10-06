package infra_test

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"gin-boilerplate/internal/config"
	. "gin-boilerplate/internal/infra"
)

const wantMaxRetries = 1

func redisConfig(host, port string) config.RedisConfig {
	return config.RedisConfig{
		Host:         host,
		Port:         port,
		DialTimeout:  500 * time.Millisecond,
		ReadTimeout:  200 * time.Millisecond,
		WriteTimeout: 200 * time.Millisecond,
		PoolSize:     10,
	}
}

func closedPort(t *testing.T) (host, port string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	host, port, err = net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split %q: %v", addr, err)
	}

	return host, port
}

func slammingServer(t *testing.T) (host, port string, accepts *atomic.Int32) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	accepts = &atomic.Int32{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			_ = conn.Close()
		}
	}()

	host, port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split %q: %v", ln.Addr(), err)
	}

	return host, port, accepts
}

func TestARefusedDialIsNotRetriedWithinOneAttempt(t *testing.T) {
	redis.SetLogger(discardRedisLogs{})
	host, port := closedPort(t)

	const ceiling = 300 * time.Millisecond

	start := time.Now()
	_, err := NewRedis(context.Background(), redisConfig(host, port))
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("NewRedis succeeded against a closed port")
	}
	if elapsed >= ceiling {
		t.Errorf("the startup ping took %v against a refused port, want under %v: the client "+
			"dials more than once per attempt. When Redis drops SYNs instead of refusing them, "+
			"each of those dials waits the full REDIS_DIAL_TIMEOUT, and a POST that needs the "+
			"idempotency claim runs into the handler timeout as a 504 instead of failing as a 503",
			elapsed.Round(time.Millisecond), ceiling)
	}
}

func TestAFailedCommandIsRetriedOnce(t *testing.T) {
	redis.SetLogger(discardRedisLogs{})
	host, port, accepts := slammingServer(t)

	_, err := NewRedis(context.Background(), redisConfig(host, port))
	if err == nil {
		t.Fatal("NewRedis succeeded against a server that closes every connection")
	}

	if got, want := accepts.Load(), int32(wantMaxRetries+1); got != want {
		t.Errorf("the startup ping connected %d times, want %d (the first attempt and "+
			"MaxRetries=%d). Every extra attempt multiplies how long a command waits on an "+
			"unreachable Redis", got, want, wantMaxRetries)
	}
}

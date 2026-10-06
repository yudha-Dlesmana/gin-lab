//go:build integration

package example_test

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/rs/xid"

	. "gin-boilerplate/internal/example"
)

type stallingProxy struct {
	ln     net.Listener
	target string
	delay  time.Duration
	armed  atomic.Bool
}

func newStallingProxy(t *testing.T, target string, delay time.Duration) *stallingProxy {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	p := &stallingProxy{ln: ln, target: target, delay: delay}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.pipe(c)
		}
	}()

	return p
}

func (p *stallingProxy) pipe(client net.Conn) {
	defer func() { _ = client.Close() }()

	server, err := net.Dial("tcp", p.target)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()

	go func() { _, _ = io.Copy(server, client) }()

	buf := make([]byte, 32<<10)
	for {
		n, err := server.Read(buf)
		if n > 0 {
			if p.armed.CompareAndSwap(true, false) {
				time.Sleep(p.delay)
			}
			if _, werr := client.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func TestAClaimWhoseReplyTimesOutIsStillOwnedByItsCaller(t *testing.T) {
	ctx := context.Background()

	proxy := newStallingProxy(t, rdb.Options().Addr, 300*time.Millisecond)
	client := redis.NewClient(&redis.Options{
		Addr:        proxy.ln.Addr().String(),
		ReadTimeout: 100 * time.Millisecond,
	})
	t.Cleanup(func() { _ = client.Close() })

	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatalf("ping through proxy: %v", err)
	}
	proxy.armed.Store(true)

	key := xid.New().String()
	id := xid.New().String()
	got, claimed, err := NewCache(client, "it").Claim(ctx, "requester", key, id)
	if err != nil {
		t.Fatalf("Claim = %v", err)
	}
	if proxy.armed.Load() {
		t.Fatal("the proxy never stalled a reply: the test did not exercise a read timeout")
	}

	if !claimed || got != id {
		t.Errorf("Claim = (%q, claimed=%v), want (%q, true): the SETNX reached Redis and set the "+
			"key to this caller's id, the reply missed ReadTimeout, go-redis retried, and the "+
			"retry's SETNX found the key taken — by this same caller. Reported as someone else's "+
			"claim, a first-time request gets 409 'still being processed' and is never created",
			got, claimed, id)
	}
}

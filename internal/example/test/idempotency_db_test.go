//go:build integration

package example_test

import (
	"context"
	"sync"
	"testing"

	. "gin-boilerplate/internal/example"
)

func assertReservedOnce(t *testing.T, requester, code string, stock, qty int32) {
	t.Helper()

	if n := requestsOf(t, requester); n != 1 {
		t.Errorf("%d requests written for one Idempotency-Key, want 1", n)
	}
	if got, want := available(t, code), stock-qty; got != want {
		t.Errorf("available = %d, want %d: the stock was reserved %d times for one key",
			got, want, (stock-got)/qty)
	}
}

func TestARepeatedKeyWithoutRedisReplaysTheFirstRequest(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	svc := service(t, nil, nil)
	k := key()
	who := "u-noredis-" + k

	first, _, err := svc.CreateRequest(ctx, who, k, []LineQty{Line(code, 2)})
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	again, replayed, err := svc.CreateRequest(ctx, who, k, []LineQty{Line(code, 2)})

	if err != nil || !replayed || again.ID != first.ID {
		t.Errorf("second = (%s, replayed=%v, %v), want %s replayed: the database is the only "+
			"thing that remembers the key when Redis is off", again.ID, replayed, err, first.ID)
	}
	if len(again.RequestLines) != 1 || again.AmountCents != first.AmountCents {
		t.Errorf("replay = %+v, want the stored request with its lines and amount", again)
	}

	assertReservedOnce(t, who, code, 10, 2)
}

func concurrentRetries(t *testing.T, code string, n int) (requester string, ids map[string]int, replays int) {
	t.Helper()

	ctx := context.Background()
	svc := service(t, nil, nil)
	k := key()
	requester = "u-race-" + k

	var mu sync.Mutex
	ids = map[string]int{}
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			req, replayed, err := svc.CreateRequest(ctx, requester, k, []LineQty{Line(code, 1)})
			if err != nil {
				t.Errorf("a retry of a key that succeeded was refused: %v", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			ids[req.ID]++
			if replayed {
				replays++
			}
		})
	}
	wg.Wait()

	return requester, ids, replays
}

func TestConcurrentRetriesOfOneKeyReplayTheWinner(t *testing.T) {
	code := resource(t, 100, 1000, 0)

	who, ids, replays := concurrentRetries(t, code, 10)

	if len(ids) != 1 || replays != 9 {
		t.Errorf("ids = %v, replays = %d, want one request and 9 replays", ids, replays)
	}
	assertReservedOnce(t, who, code, 100, 1)
}

func TestConcurrentRetriesForTheLastUnitReplayInsteadOfRunningOut(t *testing.T) {
	code := resource(t, 1, 1000, 0)

	who, ids, replays := concurrentRetries(t, code, 10)

	if len(ids) != 1 || replays != 9 {
		t.Errorf("ids = %v, replays = %d, want one request and 9 replays: a retry that "+
			"reserves before it checks the key queues on the stock row and answers 'not enough "+
			"available' for a request that already succeeded", ids, replays)
	}
	assertReservedOnce(t, who, code, 1, 1)
}

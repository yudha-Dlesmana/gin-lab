package httpclient_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

type barrier struct {
	mu      sync.Mutex
	arrived int
	n       int
	release chan struct{}
}

func newBarrier(n int) *barrier {
	return &barrier{n: n, release: make(chan struct{})}
}

func (b *barrier) wait() {
	b.mu.Lock()
	b.arrived++
	if b.arrived == b.n {
		close(b.release)
	}
	b.mu.Unlock()

	<-b.release
}

func TestIdleConnectionsAreNotCappedBelowTheTotal(t *testing.T) {
	const burst = 5

	var conns atomic.Int32
	var gate atomic.Pointer[barrier]

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gate.Load().wait()
		w.WriteHeader(http.StatusOK)
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	client := newClient(srv.URL)

	runBurst := func() {
		gate.Store(newBarrier(burst))

		var wg sync.WaitGroup
		errs := make([]error, burst)
		for i := range burst {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = client.JSON(t.Context(), http.MethodGet, "/x", nil, nil)
			}()
		}
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("request %d: %v", i, err)
			}
		}
	}

	runBurst()
	opened := conns.Load()
	if opened != burst {
		t.Fatalf("first burst opened %d connections, want %d", opened, burst)
	}

	runBurst()

	if got := conns.Load(); got != burst {
		t.Errorf("connections opened across both bursts = %d, want %d — idle connections "+
			"were dropped between them, so MaxIdleConnsPerHost is capping below MaxIdleConns", got, burst)
	}
}

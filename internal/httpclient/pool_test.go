package httpclient

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

// barrier holds every arriving request until n of them are in the handler at
// once, which is the only way to force n simultaneous connections. Firing n
// goroutines is not enough on its own: the transport happily serves them one
// after another on a single connection if they do not overlap.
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

// The transport is a clone of http.DefaultTransport with MaxIdleConnsPerHost
// raised to MaxIdleConns. The stdlib default is 0, which means
// DefaultMaxIdleConnsPerHost — two.
//
// Two is wrong here by construction rather than by measurement: one Client
// serves exactly one downstream, so every connection in its pool goes to the
// same host, and a per-host ceiling below the total ceiling can only ever
// throttle this client. It cannot protect anything.
//
// The cost of getting it wrong is invisible in a functional test and shows up
// as connection churn under load — a fresh TCP handshake, and a fresh TLS
// handshake over that, for every request past the second concurrent one.
//
// Two bursts of five, each held until all five are in flight:
//   - per-host 2   -> three of the five idle connections are dropped after the
//     first burst, so the second burst dials three more: 8 in total.
//   - per-host 100 -> all five stay in the pool and are reused: 5 in total.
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

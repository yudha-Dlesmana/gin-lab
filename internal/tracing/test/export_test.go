package tracing_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"gin-boilerplate/internal/config"
	. "gin-boilerplate/internal/tracing"
)

// exportRecorder counts both ends of the pipeline. TraceRecorded runs on the goroutine that
// ends the span, TraceExport on the batch processor's own goroutine, so the mutex guards a
// genuine race rather than a theoretical one.
type exportRecorder struct {
	mu       sync.Mutex
	calls    int
	spans    int
	failed   int
	recorded int
}

func (r *exportRecorder) TraceExport(spans int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls++
	r.spans += spans
	if err != nil {
		r.failed++
	}
}

func (r *exportRecorder) TraceRecorded(spans int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.recorded += spans
}

func (r *exportRecorder) read() (calls, spans, failed int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.calls, r.spans, r.failed
}

func (r *exportRecorder) readRecorded() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.recorded
}

func rejectingCollector(t *testing.T) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)

	return srv
}

func tracedRun(t *testing.T, endpoint string, rec Recorder, spans ...string) {
	t.Helper()
	silenceLogs(t)

	shutdown, err := Setup(context.Background(), config.TracingConfig{
		Endpoint:    endpoint,
		SampleRatio: 1,
	}, appConfig(), rec)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}

	for _, name := range spans {
		emit(name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), flushBudget)
	defer cancel()

	_ = shutdown(ctx)
}

func TestADeliveredBatchIsCountedWithItsSpans(t *testing.T) {
	srv, _ := collector(t)

	rec := &exportRecorder{}
	tracedRun(t, srv.URL, rec, "GET /a", "GET /b")

	calls, spans, failed := rec.read()
	if calls == 0 {
		t.Fatal("the exporter was never measured: the wrapper is not the one the batcher holds")
	}
	if spans != 2 {
		t.Errorf("spans = %d, want 2: the counter must move by batch size, not by batch",
			spans)
	}
	if failed != 0 {
		t.Errorf("failed exports = %d against a collector that answered 200, want 0", failed)
	}
}

func TestARefusedBatchIsCountedAsAFailure(t *testing.T) {
	rec := &exportRecorder{}
	tracedRun(t, rejectingCollector(t).URL, rec, "GET /a")

	calls, spans, failed := rec.read()
	if calls == 0 {
		t.Fatal("a refused export was never measured, so a dead collector stays invisible")
	}
	if failed == 0 {
		t.Errorf("failed exports = 0 out of %d calls: the error is swallowed, which is the "+
			"whole failure mode this metric exists for", calls)
	}
	if spans == 0 {
		t.Error("spans = 0 on a failed export: the spans that were lost are the number worth " +
			"knowing")
	}
}

func TestTheWrappedExporterStillDeliversSpans(t *testing.T) {
	srv, exported := collector(t)

	tracedRun(t, srv.URL, &exportRecorder{}, "GET /a")

	select {
	case req := <-exported:
		if got := spanNames(req); len(got) != 1 || got[0] != "GET /a" {
			t.Errorf("delivered spans = %v, want [GET /a]", got)
		}
	default:
		t.Error("nothing reached the collector: measuring the exporter must not replace it")
	}
}

func TestTracingWorksWithoutARecorder(t *testing.T) {
	srv, exported := collector(t)

	tracedRun(t, srv.URL, nil, "GET /a")

	select {
	case req := <-exported:
		if got := spanNames(req); len(got) != 1 {
			t.Errorf("delivered spans = %v, want one", got)
		}
	default:
		t.Error("a nil recorder stopped the spans, so metrics are no longer optional")
	}
}

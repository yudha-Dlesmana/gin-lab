package health

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type fakeChecker struct {
	name  string
	err   error
	pings atomic.Int32
}

func (f *fakeChecker) Name() string { return f.name }

func (f *fakeChecker) Ping(context.Context) error {
	f.pings.Add(1)
	return f.err
}

func TestReadyReportsEveryChecker(t *testing.T) {
	postgres := &fakeChecker{name: "postgres"}
	redis := &fakeChecker{name: "redis"}

	report := NewService(postgres, redis).Ready(context.Background())

	if report.Status != StatusUp {
		t.Errorf("Status = %q, want %q", report.Status, StatusUp)
	}
	if len(report.Checks) != 2 {
		t.Fatalf("len(Checks) = %d, want 2", len(report.Checks))
	}
	for _, c := range report.Checks {
		if c.Status != StatusUp {
			t.Errorf("%s: Status = %q, want %q", c.Name, c.Status, StatusUp)
		}
	}
}

func TestReadyReportsDownWhenAnyCheckerFails(t *testing.T) {
	failure := errors.New("connection refused")
	up := &fakeChecker{name: "postgres"}
	down := &fakeChecker{name: "redis", err: failure}

	report := NewService(up, down).Ready(context.Background())

	if report.Status != StatusDown {
		t.Errorf("Status = %q, want %q", report.Status, StatusDown)
	}

	// A failing checker must not hide the healthy ones: the report is what an
	// operator reads to find out which dependency is broken.
	if len(report.Checks) != 2 {
		t.Fatalf("len(Checks) = %d, want 2", len(report.Checks))
	}
	for _, c := range report.Checks {
		switch c.Name {
		case "postgres":
			if c.Status != StatusUp {
				t.Errorf("postgres: Status = %q, want %q", c.Status, StatusUp)
			}
		case "redis":
			if c.Status != StatusDown {
				t.Errorf("redis: Status = %q, want %q", c.Status, StatusDown)
			}
		}
	}
}

// The readiness body is read by whatever can reach the pod network, and a
// driver error names the host and port it failed to reach. Which dependency is
// down is the diagnostic value and it stays; why it is down belongs in the log,
// where the audience is already inside.
//
// Serialised rather than inspected field by field: a field can be dropped from
// the struct and reintroduced under another name, and only the JSON says what
// actually leaves the process.
func TestAFailingCheckKeepsItsCauseOutOfTheResponse(t *testing.T) {
	const secret = "dial tcp 10.4.2.9:6379: connection refused"

	report := NewService(&fakeChecker{name: "redis", err: errors.New(secret)}).
		Ready(context.Background())

	body, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if strings.Contains(string(body), "10.4.2.9") || strings.Contains(string(body), secret) {
		t.Errorf("the response carries the driver's error: %s", body)
	}
	if !strings.Contains(string(body), StatusDown) || !strings.Contains(string(body), "redis") {
		t.Errorf("the response no longer says which dependency is down: %s", body)
	}
}

// The cause has to survive somewhere, or removing it from the body is just
// deleting the only evidence. It goes through WarnContext with the probe's
// context, so it lands with the ids the rest of the request carries.
func TestAFailingCheckLogsItsCause(t *testing.T) {
	const cause = "dial tcp 10.4.2.9:6379: connection refused"

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	NewService(&fakeChecker{name: "redis", err: errors.New(cause)}).
		Ready(context.Background())

	line := buf.String()
	if !strings.Contains(line, cause) {
		t.Errorf("the cause reached neither the body nor the log: %s", line)
	}
	if !strings.Contains(line, `"check":"redis"`) {
		t.Errorf("the line does not name the checker: %s", line)
	}
	if !strings.Contains(line, `"level":"WARN"`) {
		t.Errorf("level is not WARN: one dependency down is already answered by the 503, "+
			"so this line explains it rather than raising a second alarm: %s", line)
	}
}

// A healthy pod is probed every few seconds forever. The admin engine runs
// without Logger for exactly that reason, and a line per successful check
// would put it back one layer down.
func TestAPassingCheckLogsNothing(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	NewService(&fakeChecker{name: "postgres"}).Ready(context.Background())

	if buf.Len() != 0 {
		t.Errorf("a healthy probe wrote %s", buf.String())
	}
}

// Draining short-circuits: hammering Postgres/Redis/MinIO while this pod is
// on its way out only steals capacity from the pods still serving.
func TestReadyReportsDrainingAndSkipsCheckers(t *testing.T) {
	checker := &fakeChecker{name: "postgres"}
	svc := NewService(checker)

	svc.Drain()
	report := svc.Ready(context.Background())

	if report.Status != StatusDraining {
		t.Errorf("Status = %q, want %q", report.Status, StatusDraining)
	}
	if report.Checks != nil {
		t.Errorf("Checks = %v, want nil while draining", report.Checks)
	}
	if got := checker.pings.Load(); got != 0 {
		t.Errorf("checker pinged %d times, want 0 while draining", got)
	}
}

// Liveness must keep answering "up" during a drain. If it fails, the kubelet
// reads the pod as hung and sends SIGKILL, cutting the drain short.
func TestLiveStaysUpWhileDraining(t *testing.T) {
	svc := NewService()
	svc.Drain()

	if got := svc.Live(); got.Status != StatusUp {
		t.Errorf("Live().Status = %q, want %q", got.Status, StatusUp)
	}
}

func TestDrainIsVisibleToConcurrentReaders(t *testing.T) {
	svc := NewService()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			_ = svc.Ready(context.Background())
		}
	}()

	svc.Drain()
	<-done

	if report := svc.Ready(context.Background()); report.Status != StatusDraining {
		t.Errorf("Status = %q, want %q", report.Status, StatusDraining)
	}
}

// The Redis and MinIO checkers share the instrumented clients the application
// uses, and the admin engine runs no otel middleware — so every probe would
// start a root span of its own, every few seconds, forever. probeSpanContext is
// a valid but deliberately unsampled parent, and ParentBased drops everything
// started beneath it
func TestProbesProduceNoSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(rec),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(1))),
	)

	// a checker that traces, the way redisotel and otelhttp do inside a Ping
	tracing := checkerFunc(func(ctx context.Context) error {
		_, span := tp.Tracer("probe").Start(ctx, "redis ping")
		defer span.End()

		if span.IsRecording() {
			t.Error("a probe span is recording, so probe traffic reaches the collector")
		}
		return nil
	})

	if report := NewService(tracing).Ready(context.Background()); report.Status != StatusUp {
		t.Fatalf("Status = %q, want %q", report.Status, StatusUp)
	}
	if got := len(rec.Ended()); got != 0 {
		t.Errorf("probes produced %d spans, want 0", got)
	}

	// the suppression must be scoped to the probe and nothing else
	_, span := tp.Tracer("probe").Start(context.Background(), "real request")
	span.End()
	if got := len(rec.Ended()); got != 1 {
		t.Errorf("spans after a normal request = %d, want 1: the suppression leaked "+
			"out of the checker and is now dropping real traffic", got)
	}
}

type checkerFunc func(ctx context.Context) error

func (checkerFunc) Name() string                     { return "tracing" }
func (f checkerFunc) Ping(ctx context.Context) error { return f(ctx) }

package health_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	. "gin-boilerplate/internal/health"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type fakeChecker struct {
	name      string
	err       error
	panicWith any
	sleep     time.Duration
	pings     atomic.Int32
}

func (f *fakeChecker) Name() string { return f.name }

func (f *fakeChecker) Ping(context.Context) error {
	f.pings.Add(1)

	if f.sleep > 0 {
		time.Sleep(f.sleep)
	}
	if f.panicWith != nil {
		panic(f.panicWith)
	}

	return f.err
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return &buf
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

func checkNamed(t *testing.T, report Report, name string) Result {
	t.Helper()

	for _, c := range report.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check named %q in %+v: the wrapper hid the dependency's name", name, report.Checks)
	return Result{}
}

func TestAnOptionalCheckerDownLeavesTheServiceReady(t *testing.T) {
	captureLogs(t)

	report := NewService(
		&fakeChecker{name: "postgres"},
		Optional(&fakeChecker{name: "redis", err: errors.New("connection refused")}),
	).Ready(context.Background())

	if report.Status != StatusUp {
		t.Errorf("Status = %q, want %q: an optional dependency took every pod out of the "+
			"Service, so routes that never touch it went down with it", report.Status, StatusUp)
	}

	redis := checkNamed(t, report, "redis")
	if redis.Status != StatusDown || !redis.Optional {
		t.Errorf("redis = %+v, want Status %q and Optional true: the outage must still show in "+
			"the body even though it no longer gates readiness", redis, StatusDown)
	}
	if postgres := checkNamed(t, report, "postgres"); postgres.Optional {
		t.Errorf("postgres reported Optional: a required check is marked as one that cannot " +
			"fail the probe")
	}
}

func TestARequiredCheckerDownStillMakesTheServiceUnready(t *testing.T) {
	captureLogs(t)

	report := NewService(
		&fakeChecker{name: "postgres", err: errors.New("connection refused")},
		Optional(&fakeChecker{name: "redis"}),
	).Ready(context.Background())

	if report.Status != StatusDown {
		t.Errorf("Status = %q, want %q: a passing optional check masked a failing required one",
			report.Status, StatusDown)
	}
}

func TestAPanickingOptionalCheckerStaysOptional(t *testing.T) {
	captureLogs(t)

	report := NewService(
		&fakeChecker{name: "postgres"},
		Optional(&fakeChecker{name: "minio", panicWith: "nil client"}),
	).Ready(context.Background())

	if report.Status != StatusUp {
		t.Errorf("Status = %q, want %q: the recover path rebuilt the result and dropped the "+
			"optional mark, so a panic in an optional dependency gates readiness again",
			report.Status, StatusUp)
	}
	if minio := checkNamed(t, report, "minio"); minio.Status != StatusDown || !minio.Optional {
		t.Errorf("minio = %+v, want Status %q and Optional true", minio, StatusDown)
	}
}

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

func TestProbesProduceNoSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(rec),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(1))),
	)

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

	_, span := tp.Tracer("probe").Start(context.Background(), "real request")
	span.End()
	if got := len(rec.Ended()); got != 1 {
		t.Errorf("spans after a normal request = %d, want 1: the suppression leaked "+
			"out of the checker and is now dropping real traffic", got)
	}
}

func TestAPanickingCheckerBecomesADownReportInsteadOfACrash(t *testing.T) {
	captureLogs(t)

	boom := &fakeChecker{name: "minio", panicWith: "nil client"}
	fine := &fakeChecker{name: "postgres"}

	report := NewService(boom, fine).Ready(context.Background())

	if report.Status != StatusDown {
		t.Errorf("Status = %q, want %q", report.Status, StatusDown)
	}
	if len(report.Checks) != 2 {
		t.Fatalf("len(Checks) = %d, want 2: a panicking checker left a hole in the report",
			len(report.Checks))
	}

	for _, c := range report.Checks {
		switch c.Name {
		case "minio":
			if c.Status != StatusDown {
				t.Errorf("minio: Status = %q, want %q", c.Status, StatusDown)
			}
		case "postgres":
			if c.Status != StatusUp {
				t.Errorf("postgres: Status = %q, want %q: one checker panicking took a healthy "+
					"one down with it", c.Status, StatusUp)
			}
		default:
			t.Errorf("unexpected check %q: the panicking checker lost its name and the report "+
				"cannot say which dependency failed", c.Name)
		}
	}
}

// Without the recover in check, this test does not fail — the whole test binary dies with it,
// which is exactly what the process does when kubelet calls /health/ready every five seconds.
func TestAPanickingCheckerLeavesTheServiceAnswering(t *testing.T) {
	captureLogs(t)

	svc := NewService(&fakeChecker{name: "minio", panicWith: errors.New("nil client")})

	for range 3 {
		if report := svc.Ready(context.Background()); report.Status != StatusDown {
			t.Fatalf("Status = %q, want %q", report.Status, StatusDown)
		}
	}
}

func TestAPanickingCheckerKeepsItsPanicOutOfTheResponse(t *testing.T) {
	captureLogs(t)

	const secret = "runtime error: invalid memory address at 10.4.2.9"

	report := NewService(&fakeChecker{name: "minio", panicWith: secret}).
		Ready(context.Background())

	body, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if strings.Contains(string(body), secret) || strings.Contains(string(body), "goroutine") {
		t.Errorf("the response carries the panic value or its stack: %s", body)
	}
	if !strings.Contains(string(body), "minio") || !strings.Contains(string(body), StatusDown) {
		t.Errorf("the response no longer says which dependency is down: %s", body)
	}
}

func TestAPanickingCheckerLogsAtErrorWithItsStack(t *testing.T) {
	const cause = "nil client"

	buf := captureLogs(t)

	NewService(&fakeChecker{name: "minio", panicWith: cause}).Ready(context.Background())

	line := buf.String()
	if !strings.Contains(line, cause) {
		t.Errorf("the panic value reached neither the body nor the log: %s", line)
	}
	if !strings.Contains(line, `"check":"minio"`) {
		t.Errorf("the line does not name the checker: %s", line)
	}
	if !strings.Contains(line, `"stack":"goroutine`) {
		t.Errorf("the line carries no stack, so the only record of where the panic came from "+
			"is gone: %s", line)
	}
	if !strings.Contains(line, `"level":"ERROR"`) {
		t.Errorf("level is not ERROR: a dependency being down is WARN because it is expected, "+
			"but a checker panicking is a bug in this process and nothing else will report "+
			"it: %s", line)
	}
}

func TestAPanickingCheckerReportsLatencyInMilliseconds(t *testing.T) {
	captureLogs(t)

	const slept = 20 * time.Millisecond

	report := NewService(&fakeChecker{name: "minio", sleep: slept, panicWith: "boom"}).
		Ready(context.Background())

	if len(report.Checks) != 1 {
		t.Fatalf("len(Checks) = %d, want 1", len(report.Checks))
	}

	got := report.Checks[0].LatencyMs
	if got < slept.Milliseconds() {
		t.Errorf("LatencyMs = %d, want at least %d: the panic path is not measuring from the "+
			"start of the check", got, slept.Milliseconds())
	}
	if got > 1000 {
		t.Errorf("LatencyMs = %d for a check that took %s: the field is milliseconds, so the "+
			"panic path is reporting a different unit and a checker that died instantly reads "+
			"as one that hung", got, slept)
	}
}

type checkerFunc func(ctx context.Context) error

func (checkerFunc) Name() string                     { return "tracing" }
func (f checkerFunc) Ping(ctx context.Context) error { return f(ctx) }

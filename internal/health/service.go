package health

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"
)

var probeSpanContext = trace.NewSpanContext(trace.SpanContextConfig{
	TraceID: trace.TraceID{1},
	SpanID:  trace.SpanID{1},
})

type Checker interface {
	Name() string
	Ping(ctx context.Context) error
}

const (
	StatusUp       = "up"
	StatusDown     = "down"
	StatusDraining = "draining"
)

type optionalChecker struct{ Checker }

func Optional(c Checker) Checker { return optionalChecker{c} }

type Service struct {
	checkers []Checker
	timeout  time.Duration
	draining atomic.Bool
}

func NewService(checkers ...Checker) *Service {
	return &Service{
		checkers: checkers,
		timeout:  2 * time.Second,
	}
}

func (s *Service) Live() Report {
	return Report{Status: StatusUp}
}

func (s *Service) Ready(ctx context.Context) Report {
	if s.draining.Load() {
		return Report{Status: StatusDraining}
	}

	results := make([]Result, len(s.checkers))
	var wg sync.WaitGroup
	for i, c := range s.checkers {
		wg.Add(1)
		go func(i int, c Checker) {
			defer wg.Done()
			results[i] = s.check(ctx, c)
			_, results[i].Optional = c.(optionalChecker)
		}(i, c)
	}
	wg.Wait()

	report := Report{Status: StatusUp, Checks: results}
	for _, r := range results {
		if r.Status == StatusDown && !r.Optional {
			report.Status = StatusDown
			break
		}
	}
	return report
}

func (s *Service) Drain() { s.draining.Store(true) }

func (s *Service) check(ctx context.Context, c Checker) (res Result) {
	name := c.Name()
	ctx = trace.ContextWithSpanContext(ctx, probeSpanContext)

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	start := time.Now()
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		slog.ErrorContext(ctx, "health check panicked",
			slog.String("check", name),
			slog.Any("panic", r),
			slog.String("stack", string(debug.Stack())),
		)
		res = Result{
			Name:      name,
			Status:    StatusDown,
			LatencyMs: time.Since(start).Milliseconds(),
		}
	}()

	err := c.Ping(ctx)

	res = Result{
		Name:      name,
		Status:    StatusUp,
		LatencyMs: time.Since(start).Milliseconds(),
	}
	if err != nil {
		res.Status = StatusDown
		slog.WarnContext(ctx, "health check failed",
			slog.String("check", name),
			slog.String("error", err.Error()),
		)
	}

	return res
}

package health

import (
	"context"
	"log/slog"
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
		}(i, c)
	}
	wg.Wait()

	report := Report{Status: StatusUp, Checks: results}
	for _, r := range results {
		if r.Status == StatusDown {
			report.Status = StatusDown
			break
		}
	}
	return report
}

func (s *Service) Drain() { s.draining.Store(true) }

func (s *Service) check(ctx context.Context, c Checker) Result {
	ctx = trace.ContextWithSpanContext(ctx, probeSpanContext)

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	start := time.Now()
	err := c.Ping(ctx)

	res := Result{
		Name:      c.Name(),
		Status:    StatusUp,
		LatencyMs: time.Since(start).Milliseconds(),
	}
	if err != nil {
		res.Status = StatusDown
		slog.WarnContext(ctx, "health check failed",
			slog.String("check", c.Name()),
			slog.String("error", err.Error()),
		)
	}
	return res
}

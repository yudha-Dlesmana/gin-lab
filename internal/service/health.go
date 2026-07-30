package service

import (
	"context"
	"sync"
	"time"

	"gin-boilerplate/internal/dto"
)

type Checker interface {
	Name() string
	Ping(ctx context.Context) error
}

const (
	StatusUp   = "up"
	StatusDown = "down"
)

type HealthService struct {
	checkers []Checker
	timeout  time.Duration
}

func NewHealthService(checkers ...Checker) *HealthService {
	return &HealthService{
		checkers: checkers,
		timeout:  2 * time.Second,
	}
}

func (s *HealthService) Live() dto.HealthReport {
	return dto.HealthReport{Status: StatusUp}
}

func (s *HealthService) Ready(ctx context.Context) dto.HealthReport {
	results := make([]dto.HealthResult, len(s.checkers))

	var wg sync.WaitGroup
	for i, c := range s.checkers {
		wg.Add(1)
		go func(i int, c Checker) {
			defer wg.Done()
			results[i] = s.check(ctx, c)
		}(i, c)
	}
	wg.Wait()

	report := dto.HealthReport{Status: StatusUp, Health: results}
	for _, r := range results {
		if r.Status == StatusDown {
			report.Status = StatusDown
			break
		}
	}
	return report
}

func (s *HealthService) check(ctx context.Context, c Checker) dto.HealthResult {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	start := time.Now()
	err := c.Ping(ctx)

	res := dto.HealthResult{
		Name:      c.Name(),
		Status:    StatusUp,
		LatencyMs: time.Since(start).Milliseconds(),
	}
	if err != nil {
		res.Status = StatusDown
		res.Error = err.Error()
	}
	return res
}

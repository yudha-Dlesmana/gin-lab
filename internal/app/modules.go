package app

import (
	"fmt"
	"time"

	"github.com/go-redis/redis_rate/v10"

	"gin-boilerplate/internal/auth"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/example"
	"gin-boilerplate/internal/health"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/router"
	"gin-boilerplate/internal/httpclient"
	"gin-boilerplate/internal/metrics"
	"gin-boilerplate/internal/profiling"
)

type modules struct {
	admin     []router.Registrar
	api       []router.Registrar
	health    *health.Service
	metrics   *metrics.Metrics
	auth      middleware.Verifier
	ratelimit *middleware.RateLimitOptions
}

func (a *App) buildModules(c *connections, cfg config.Config, metricSvc *metrics.Metrics) (modules, error) {
	checkers := []health.Checker{
		health.NewPostgresChecker(c.sql),
		health.NewRedisChecker(c.redis),
		health.NewMinioChecker(c.minio, cfg.Minio.Bucket),
	}

	var verifier middleware.Verifier
	if cfg.Auth.Enabled {
		v, err := auth.New(cfg.Auth)
		if err != nil {
			return modules{}, fmt.Errorf("setup auth: %w", err)
		}
		a.closers = append(a.closers, v.Close)
		checkers = append(checkers, v)
		verifier = v
	}

	var limiter *middleware.RateLimitOptions
	if cfg.RateLimit.Enabled {
		limiter = &middleware.RateLimitOptions{
			Limiter: redis_rate.NewLimiter(c.redis),
			Limit: redis_rate.Limit{
				Rate:   cfg.RateLimit.RPS,
				Burst:  cfg.RateLimit.Burst,
				Period: time.Second,
			},
			Key:      middleware.SubjectOrIP(cfg.App.Name),
			Recorder: metricSvc,
		}
	}
	metricSvc.SetFeatureEnabled(metrics.FeatureAuth, verifier != nil)
	metricSvc.SetFeatureEnabled(metrics.FeatureRateLimit, limiter != nil)
	metricSvc.SetFeatureEnabled(metrics.FeatureTracing, cfg.Tracing.Enabled)

	healthSvc := health.NewService(checkers...)
	profiling.Apply(cfg.Profiling)

	downstreamClient := httpclient.New(cfg.Outbound, cfg.Downstream.ExampleURL)
	a.closers = append(a.closers, downstreamClient.Close)

	exampleSvc := example.NewService(
		example.NewRepository(c.gorm),
		example.NewCache(c.redis, cfg.App.Name),
		example.NewStorage(c.minio, cfg.Minio.Bucket),
		example.NewDownstream(downstreamClient),
	)

	return modules{
		admin: []router.Registrar{
			health.NewHandler(healthSvc),
			metrics.NewHandler(metricSvc),
			profiling.NewHandler(),
		},
		api: []router.Registrar{
			example.NewHandler(exampleSvc),
		},
		health:    healthSvc,
		metrics:   metricSvc,
		auth:      verifier,
		ratelimit: limiter,
	}, nil
}

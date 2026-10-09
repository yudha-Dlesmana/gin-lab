package app

import (
	"fmt"
	"slices"
	"time"

	"github.com/go-redis/redis_rate/v10"

	"gin-boilerplate/internal/auth"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/example"
	"gin-boilerplate/internal/health"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/router"
	"gin-boilerplate/internal/httpclient"
	"gin-boilerplate/internal/messaging"
	"gin-boilerplate/internal/metrics"
	"gin-boilerplate/internal/profiling"
	"gin-boilerplate/internal/tracing"
)

type modules struct {
	admin     []router.Registrar
	api       []router.Registrar
	health    *health.Service
	metrics   *metrics.Metrics
	auth      middleware.Verifier
	ratelimit *middleware.RateLimitOptions
	publisher *messaging.Publisher
	consumer  *messaging.Consumer
}

func (a *App) buildModules(c *connections, cfg config.Config, metricSvc *metrics.Metrics) (modules, error) {
	checkers := []health.Checker{
		health.NewPostgresChecker(c.sql),
	}
	if c.redis != nil {
		checkers = append(checkers, health.Optional(health.NewRedisChecker(c.redis)))
	}
	if c.rabbit != nil {
		checkers = append(checkers, health.Optional(health.NewRabbitChecker(c.rabbit)))
	}
	if c.minio != nil {
		checkers = append(checkers, health.Optional(health.NewMinioChecker(c.minio, cfg.Minio.Bucket)))
	}

	var verifier middleware.Verifier
	if cfg.Auth.Enabled {
		v, err := auth.New(cfg.Auth)
		if err != nil {
			return modules{}, fmt.Errorf("setup auth: %w", err)
		}
		a.closers = append(a.closers, v.Close)
		checkers = append(checkers, health.Optional(v))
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
			Key:        middleware.SubjectOnly(cfg.App.Name),
			Recorder:   metricSvc,
			FailClosed: cfg.RateLimit.FailMode == config.FailModeClosed,
		}
	}
	metricSvc.SetFeatureEnabled(metrics.FeatureRedis, c.redis != nil)
	metricSvc.SetFeatureEnabled(metrics.FeatureRabbitMQ, c.rabbit != nil)
	metricSvc.SetFeatureEnabled(metrics.FeatureMinio, c.minio != nil)
	metricSvc.SetFeatureEnabled(metrics.FeatureAuth, verifier != nil)
	metricSvc.SetFeatureEnabled(metrics.FeatureRateLimit, limiter != nil)
	metricSvc.SetFeatureEnabled(metrics.FeatureTracing, tracing.Exporting(cfg.Tracing))

	var publisher *messaging.Publisher
	if c.rabbit != nil {
		publisher = messaging.NewPublisher(
			c.rabbit,
			cfg.RabbitMQ.Exchange,
			cfg.RabbitMQ.PublishTimeout,
			metricSvc,
		)
		a.closers = append(a.closers, publisher.Close)
	}
	// scaffold:drop-begin
	var settlement *httpclient.Client
	if cfg.Settlement.URL != "" {
		settlement = httpclient.New(cfg.Outbound, cfg.Settlement.URL)
		a.closers = append(a.closers, settlement.Close)
	}

	ex := example.New(example.Deps{
		DB:         c.gorm,
		Redis:      c.redis,
		Minio:      c.minio,
		Bucket:     cfg.Minio.Bucket,
		Namespace:  cfg.App.Name,
		Publisher:  publisher,
		Settlement: settlement,
	})
	// scaffold:drop-end

	consumer := newConsumer(
		c, cfg, metricSvc, publisher,
		mergeHandlers(
			// scaffold:drop-begin
			ex.MessageHandlers(),
			// scaffold:drop-end
		),
	)

	healthSvc := health.NewService(checkers...)
	profiling.Apply(cfg.Profiling)

	return modules{
		admin: []router.Registrar{
			health.NewHandler(healthSvc),
			metrics.NewHandler(metricSvc),
			profiling.NewHandler(),
		},
		api: slices.Concat(
			[]router.Registrar{},
			// scaffold:drop-begin
			ex.Registrars(),
			// scaffold:drop-end
		),
		health:    healthSvc,
		metrics:   metricSvc,
		auth:      verifier,
		ratelimit: limiter,
		publisher: publisher,
		consumer:  consumer,
	}, nil
}

func newConsumer(
	c *connections,
	cfg config.Config,
	rec *metrics.Metrics,
	pub *messaging.Publisher,
	handler map[string]messaging.Handler,
) *messaging.Consumer {
	if c.rabbit == nil || len(handler) == 0 {
		return nil
	}
	retryExchange, _ := messaging.RetryName(cfg.RabbitMQ)
	return messaging.NewConsumer(
		messaging.ConsumerOptions{
			Conn:          c.rabbit,
			Queue:         cfg.RabbitMQ.Queue,
			Tag:           cfg.App.Name,
			Prefetch:      cfg.RabbitMQ.Prefetch,
			Recorder:      rec,
			Republisher:   pub,
			RetryExchange: retryExchange,
			MaxAttempt:    cfg.RabbitMQ.MaxAttempts,
			RetryDelay:    cfg.RabbitMQ.RetryDelay,
			Handlers:      handler,
		},
	)

}

func mergeHandlers(
	sets ...map[string]messaging.Handler,
) map[string]messaging.Handler {
	out := make(map[string]messaging.Handler)
	for _, set := range sets {
		for key, h := range set {
			if _, dup := out[key]; dup {
				panic("messaging: routing key " + key + " has two handlers")
			}
			out[key] = h
		}
	}
	return out
}

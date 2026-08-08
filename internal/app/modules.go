package app

import (
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/example"
	"gin-boilerplate/internal/health"
	"gin-boilerplate/internal/http/router"
	"gin-boilerplate/internal/httpclient"
	"gin-boilerplate/internal/metrics"
	"gin-boilerplate/internal/profiling"
)

type modules struct {
	admin   []router.Registrar
	api     []router.Registrar
	health  *health.Service
	metrics *metrics.Metrics
}

func (a *App) buildModules(c *connections, cfg config.Config) modules {
	healthSvc := health.NewService(
		health.NewPostgresChecker(c.sql),
		health.NewRedisChecker(c.redis),
		health.NewMinioChecker(c.minio, cfg.Minio.Bucket),
	)
	metricSvc := metrics.New()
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
		health:  healthSvc,
		metrics: metricSvc,
	}
}

package app

import (
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"
	"gin-boilerplate/internal/http/router"
	"gin-boilerplate/internal/metrics"
)

type modules struct {
	admin   []router.Registrar
	api     []router.Registrar
	health  *health.Service
	metrics *metrics.Metrics
}

func buildModules(c *connections, cfg config.Config) modules {
	healthSvc := health.NewService(
		health.NewPostgresChecker(c.sql),
		health.NewRedisChecker(c.redis),
		health.NewMinioChecker(c.minio, cfg.Minio.Bucket),
	)
	metricSvc := metrics.New()

	return modules{
		admin: []router.Registrar{
			health.NewHandler(healthSvc),
			metrics.NewHandler(metricSvc),
		},
		api: []router.Registrar{
			// business modules
		},
		health:  healthSvc,
		metrics: metricSvc,
	}
}

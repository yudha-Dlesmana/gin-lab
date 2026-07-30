package app

import (
	"gin-boilerplate/internal/config"

	"gin-boilerplate/internal/health"
)

type handlers struct {
	health *health.HealthHandler
}

func buildHandlers(c *connections, mCfg config.MinioConfig) handlers {
	healthSvc := health.NewHealthService(
		health.NewHealthRepository(c.sql),
		health.NewHealthRedis(c.redis),
		health.NewHealthStorage(c.minio, mCfg.Bucket),
	)
	return handlers{
		health: health.NewHealthHandler(healthSvc),
	}
}

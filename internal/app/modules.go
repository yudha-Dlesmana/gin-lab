package app

import (
	"gin-boilerplate/internal/config"

	"gin-boilerplate/internal/health"
)

type handlers struct {
	health *health.Handler
}

func buildHandlers(c *connections, mCfg config.MinioConfig) handlers {
	healthSvc := health.NewService(
		health.NewRepository(c.sql),
		health.NewRedis(c.redis),
		health.NewStorage(c.minio, mCfg.Bucket),
	)
	return handlers{
		health: health.NewHandler(healthSvc),
	}
}

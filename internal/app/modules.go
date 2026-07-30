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
		health.NewPostgresChecker(c.sql),
		health.NewRedisChecker(c.redis),
		health.NewMinioChecker(c.minio, mCfg.Bucket),
	)
	return handlers{
		health: health.NewHandler(healthSvc),
	}
}

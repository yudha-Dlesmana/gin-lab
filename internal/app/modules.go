package app

import (
	"gin-boilerplate/internal/cache"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/handler"
	"gin-boilerplate/internal/repository"
	"gin-boilerplate/internal/service"
	"gin-boilerplate/internal/storage"
)

type handlers struct {
	health *handler.HealthHandler
}

func buildHandlers(c *connections, mCfg config.MinioConfig) handlers {
	healthSvc := service.NewHealthService(
		repository.NewHealthRepository(c.sql),
		cache.NewHealthRedis(c.redis),
		storage.NewHealthStorage(c.minio, mCfg.Bucket),
	)
	return handlers{
		health: handler.NewHealthHandler(healthSvc),
	}
}

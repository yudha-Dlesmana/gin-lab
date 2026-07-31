package app

import (
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"
	"gin-boilerplate/internal/http/router"
)

type modules struct {
	system []router.Registrar
	api    []router.Registrar
}
type handlers struct {
	health *health.Handler
}

func buildHandlers(c *connections, cfg config.Config) modules {
	healthSvc := health.NewService(
		health.NewPostgresChecker(c.sql),
		health.NewRedisChecker(c.redis),
		health.NewMinioChecker(c.minio, cfg.Minio.Bucket),
	)
	return modules{
		system: []router.Registrar{
			health.NewHandler(healthSvc),
		},
		api: []router.Registrar{
			// business modules
		},
	}
}

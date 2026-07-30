package router

import (
	_ "gin-boilerplate/docs"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/handler"
	"net/http"

	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"

	"github.com/gin-gonic/gin"
)

func New(health *handler.HealthHandler, cfg config.AppConfig) *gin.Engine {
	engine := gin.New()
	engine.Use(gin.Recovery())

	h := engine.Group("/health")
	{
		h.GET("/live", health.Live)
		h.GET("/ready", health.Ready)
	}

	if cfg.IsDevelopment() {
		engine.GET("/", func(ctx *gin.Context) {
			ctx.Redirect(http.StatusTemporaryRedirect, "/swagger/index.html")
		})
		engine.GET(
			"/swagger/*any",
			ginSwagger.WrapHandler(swaggerFiles.Handler),
		)
	}

	return engine
}

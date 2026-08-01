package router

import (
	"fmt"
	_ "gin-boilerplate/docs"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"net/http"

	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"

	"github.com/gin-gonic/gin"
)

const apiBasePath = "/api/v1"

type Options struct {
	Config config.AppConfig
	System []Registrar
	API    []Registrar
}

func New(opts Options) *gin.Engine {
	engine := gin.New()
	_ = engine.SetTrustedProxies(nil)

	engine.Use(
		middleware.Logger("/health/live", "/health/ready"),
		middleware.Recovery(),
		middleware.RequestID(),
	)

	seen := make(map[string]struct{})
	mount(engine.Group("/"), opts.System, seen)
	mount(engine.Group(apiBasePath), opts.API, seen)

	if opts.Config.IsDevelopment() {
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

func mount(parent *gin.RouterGroup, mods []Registrar, seen map[string]struct{}) {
	for _, m := range mods {
		g := parent.Group(m.Prefix())
		if _, dup := seen[g.BasePath()]; dup {
			panic(fmt.Sprintf("router: duplicate prefix %q from %T", g.BasePath(), m))
		}
		seen[g.BasePath()] = struct{}{}
		m.RegisterRoutes(g)
	}
}

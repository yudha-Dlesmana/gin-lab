package router

import (
	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/http/middleware"
)

type Registrar interface {
	Prefix() string
	RegisterRoutes(g *gin.RouterGroup)
}

type PublicRouter interface {
	PublicRoutes() []string
}

type LimitedRouter interface {
	LimitedRoutes() map[string]middleware.RouteLimit
}

package router

import (
	"gin-boilerplate/internal/http/middleware"

	"github.com/gin-gonic/gin"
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

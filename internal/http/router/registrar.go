package router

import "github.com/gin-gonic/gin"

type Registrar interface {
	Prefix() string
	RegisterRoutes(g *gin.RouterGroup)
}

type PublicRouter interface {
	PublicRoutes() []string
}

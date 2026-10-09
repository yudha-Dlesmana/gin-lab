package example

import (
	"time"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/http/middleware"
)

func (h *ResourceHandler) Prefix() string { return "/resources" }

func (h *ResourceHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("", h.List)
	g.GET("/:code", h.Get)
}

func (h *ResourceHandler) PublicRoutes() []string {
	return []string{
		"GET /resources",
		"GET /resources/:code",
	}
}

func (h *RequestHandler) Prefix() string { return "/requests" }

func (h *RequestHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.POST("", h.Create)
	g.GET("", h.List)
	g.GET("/:id", h.Get)
	g.POST("/:id/receipt", h.UploadReceipt)
	g.POST("/:id/cancel", h.Cancel)
}

func (h *RequestHandler) LimitedRoutes() map[string]middleware.RouteLimit {
	return map[string]middleware.RouteLimit{
		"POST /requests": {Rate: 30, Burst: 10, Period: time.Minute},
	}
}

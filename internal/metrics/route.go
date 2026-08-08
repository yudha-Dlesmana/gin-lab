package metrics

import "github.com/gin-gonic/gin"

func (h *Handler) Prefix() string { return "/metrics" }

func (h *Handler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("", h.Expose)
}

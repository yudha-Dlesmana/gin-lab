package health

import "github.com/gin-gonic/gin"

func (h *Handler) Prefix() string { return "/health" }

func (h *Handler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/live", h.Live)
	g.GET("/ready", h.Ready)
}

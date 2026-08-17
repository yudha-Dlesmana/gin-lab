package example

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func (h *Handler) Prefix() string { return "/examples" }

func (h *Handler) RegisterRoutes(g *gin.RouterGroup) {
	g.POST("", h.Create)
	g.GET("", h.List)
	g.GET("/:id", h.Get)
	g.PUT("/:id", h.Update)
	g.DELETE("/:id", h.Delete)
	g.PUT("/:id/ava", h.SetAva)
}

func (h *Handler) PublicRoutes() []string {
	return []string{
		http.MethodGet + " " + h.Prefix(),
		http.MethodGet + " " + h.Prefix() + "/:id",
	}
}

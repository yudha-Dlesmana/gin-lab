package metrics

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Handler struct {
	h http.Handler
}

func NewHandler(m *Metrics) *Handler {
	return &Handler{
		h: promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{
			Registry: m.registry,
		}),
	}
}

func (h *Handler) Expose(c *gin.Context) {
	h.h.ServeHTTP(c.Writer, c.Request)
}

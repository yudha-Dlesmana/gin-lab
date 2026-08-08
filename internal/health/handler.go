package health

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) Live(c *gin.Context) {
	c.JSON(http.StatusOK, h.svc.Live())
}

func (h *Handler) Ready(c *gin.Context) {
	report := h.svc.Ready(c.Request.Context())

	status := http.StatusOK
	if report.Status != StatusUp {
		status = http.StatusServiceUnavailable
	}

	c.JSON(status, report)
}

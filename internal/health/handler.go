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

// @Summary			Liveness probe
// @Description		...
// @Tags			health
// @Produce			json
// @Success			200 {object} health.Report
// @Router			/health/live [get]
func (h *Handler) Live(c *gin.Context) {
	c.JSON(http.StatusOK, h.svc.Live())
}

// @Summary			Readiness probe
// @Description		Check Postgres/Redis/Minio paralel. timeout 2s per checker
// @Tags			health
// @Produce			json
// @Success			200 {object} health.Report
// @Failure			503 {object} health.Report
// @Router			/health/ready [get]
func (h *Handler) Ready(c *gin.Context) {
	report := h.svc.Ready(c.Request.Context())

	status := http.StatusOK
	if report.Status == StatusDown {
		status = http.StatusServiceUnavailable
	}

	c.JSON(status, report)
}

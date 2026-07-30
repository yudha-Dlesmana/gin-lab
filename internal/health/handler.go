package health

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type HealthHandler struct {
	svc *HealthService
}

func NewHealthHandler(svc *HealthService) *HealthHandler {
	return &HealthHandler{svc: svc}
}

// @Summary			Liveness probe
// @Description		...
// @Tags			health
// @Produce			json
// @Success			200 {object} dto.HealthReport
// @Router			/health/live [get]
func (h *HealthHandler) Live(c *gin.Context) {
	c.JSON(http.StatusOK, h.svc.Live())
}

// @Summary			Readiness probe
// @Description		Check Postgres/Redis/Minio paralel. timeout 2s per checker
// @Tags			health
// @Produce			json
// @Success			200 {object} dto.HealthReport
// @Failure			503 {object} dto.HealthReport
// @Router			/health/ready [get]
func (h *HealthHandler) Ready(c *gin.Context) {
	report := h.svc.Ready(c.Request.Context())

	status := http.StatusOK
	if report.Status == StatusDown {
		status = http.StatusServiceUnavailable
	}

	c.JSON(status, report)
}

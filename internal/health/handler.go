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

// Live reports that the process is up. It never touches a dependency
// a failing database must not make the kubelet restart a healthy pod
func (h *Handler) Live(c *gin.Context) {
	c.JSON(http.StatusOK, h.svc.Live())
}

// Ready checks Postgres, Redis and Minio in parallel with a 2s budget
// per checker, and answers 503 once draining has started. Served on the
// admin port only
func (h *Handler) Ready(c *gin.Context) {
	report := h.svc.Ready(c.Request.Context())

	status := http.StatusOK
	if report.Status != StatusUp {
		status = http.StatusServiceUnavailable
	}

	c.JSON(status, report)
}

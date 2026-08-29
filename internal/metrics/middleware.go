package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/http/reqctx"
)

func (m *Metrics) Middleware() gin.HandlerFunc {
	return func(gctx *gin.Context) {
		start := time.Now()
		method := gctx.Request.Method

		m.inFlight.Inc()

		defer func() {
			m.inFlight.Dec()

			path := gctx.FullPath()
			if path == "" {
				path = unmatched
			}

			status := gctx.Writer.Status()
			if reqctx.TimedOut(gctx.Request.Context()) {
				status = http.StatusGatewayTimeout
			}
			m.duration.WithLabelValues(
				method,
				path,
				strconv.Itoa(status),
			).Observe(time.Since(start).Seconds())
		}()

		gctx.Next()
	}
}

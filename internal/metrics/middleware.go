package metrics

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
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

			m.duration.WithLabelValues(
				method,
				path,
				strconv.Itoa(gctx.Writer.Status()),
			).Observe(time.Since(start).Seconds())
		}()

		gctx.Next()
	}
}

package middleware

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/http/reqctx"
)

func Logger() gin.HandlerFunc {
	return func(gctx *gin.Context) {
		start := time.Now()

		method := gctx.Request.Method
		path := gctx.Request.URL.Path
		query := gctx.Request.URL.RawQuery

		defer func() {
			ctx := gctx.Request.Context()

			status := gctx.Writer.Status()
			if reqctx.TimedOut(ctx) {
				status = http.StatusGatewayTimeout
			}

			attrs := []any{
				slog.String("method", method),
				slog.String("path", path),
				slog.Int("status", status),
				slog.String("latency", time.Since(start).String()),
				slog.String("ip", gctx.ClientIP()),
			}
			if sub := reqctx.Subject(ctx); sub != "" {
				attrs = append(attrs, slog.String("sub", sub))
			}
			if query != "" {
				attrs = append(attrs, slog.String("query", query))
			}
			slog.Log(ctx, levelFor(status), "request", attrs...)
		}()
		gctx.Next()
	}
}

func levelFor(status int) slog.Level {
	switch {
	case status >= http.StatusInternalServerError:
		return slog.LevelWarn
	default:
		return slog.LevelInfo
	}
}

package middleware

import (
	"log/slog"
	"net/http"
	"time"

	"gin-boilerplate/internal/http/reqctx"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"
)

func Logger() gin.HandlerFunc {
	return func(gctx *gin.Context) {
		start := time.Now()

		method := gctx.Request.Method
		path := gctx.Request.URL.Path
		query := gctx.Request.URL.RawQuery

		defer func() {
			status := gctx.Writer.Status()
			ctx := gctx.Request.Context()

			attrs := []any{
				slog.String("method", method),
				slog.String("path", path),
				slog.Int("status", status),
				slog.Duration("latency", time.Since(start)),
				slog.String("ip", gctx.ClientIP()),
				slog.String("request_id", reqctx.RequestID(ctx)),
			}
			if query != "" {
				attrs = append(attrs, slog.String("query", query))
			}
			if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
				attrs = append(attrs,
					slog.String("trace_id", sc.TraceID().String()),
					slog.String("span_id", sc.SpanID().String()),
				)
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

package middleware

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"runtime/debug"
	"strings"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/response"
)

func Recovery() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			if isBrokenPipe(r) {
				slog.WarnContext(ctx.Request.Context(), "connection lost",
					slog.String("method", ctx.Request.Method),
					slog.String("path", ctx.Request.URL.Path),
				)
				ctx.Abort()
				return
			}
			cause := fmt.Errorf("panic: %v\n%s", r, debug.Stack())
			response.Error(ctx, apperror.Internal(cause))
		}()
		ctx.Next()
	}
}

func isBrokenPipe(r any) bool {
	opErr, ok := r.(*net.OpError)
	if !ok {
		return false
	}

	var sysErr *os.SyscallError
	if !errors.As(opErr.Err, &sysErr) {
		return false
	}
	msg := strings.ToLower(sysErr.Error())

	return strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection reset by peer")
}

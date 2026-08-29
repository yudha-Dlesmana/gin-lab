package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/rs/xid"

	"gin-boilerplate/internal/http/reqctx"
)

const HeaderRequestID = "X-Request-Id"

const maxRequestIDLen = 64

func RequestID() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		id := sanitizeID(ctx.GetHeader(HeaderRequestID))
		if id == "" {
			id = xid.New().String()
		}
		ctx.Header(HeaderRequestID, id)
		ctx.Request = ctx.Request.WithContext(
			reqctx.WithRequestID(ctx.Request.Context(), id),
		)
		ctx.Next()
	}
}

func sanitizeID(id string) string {
	if id == "" || len(id) > maxRequestIDLen {
		return ""
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
		default:
			return ""
		}
	}
	return id
}

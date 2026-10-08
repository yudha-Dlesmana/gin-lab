package middleware

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/auth"
	"gin-boilerplate/internal/http/reqctx"
	"gin-boilerplate/internal/http/response"
)

const (
	HeaderAuthorization = "Authorization"
	bearerScheme        = "bearer"
)

type Verifier interface {
	Verify(ctx context.Context, token string) (string, error)
}
type AuthRecorder interface {
	AuthRejected(reason string)
}
type nopAuthRecorder struct{}

func (nopAuthRecorder) AuthRejected(string) {}

func Auth(v Verifier, skip func(c *gin.Context) bool, rec AuthRecorder) gin.HandlerFunc {
	if rec == nil {
		rec = nopAuthRecorder{}
	}
	return func(c *gin.Context) {
		if skip != nil && skip(c) {
			c.Next()

			return
		}

		raw, ok := bearer(c.GetHeader(HeaderAuthorization))
		if !ok {
			rec.AuthRejected(auth.ReasonMissing)
			response.Error(c, apperror.Unauthorized("a bearer token is required"))

			return
		}

		ctx := c.Request.Context()

		sub, err := v.Verify(ctx, raw)
		if err != nil {
			if appErr, ok := errors.AsType[*apperror.Error](err); ok {
				response.Error(c, appErr)

				return
			}
			rec.AuthRejected(auth.Reason(err))
			slog.DebugContext(ctx, "token rejected",
				slog.String("route", c.FullPath()),
				slog.String("error", err.Error()),
			)
			response.Error(c, apperror.Unauthorized("the token is not valid"))

			return
		}
		c.Request = c.Request.WithContext(reqctx.WithSubject(ctx, sub))
		c.Next()
	}
}

func bearer(header string) (string, bool) {
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, bearerScheme) {
		return "", false
	}
	token = strings.TrimSpace(token)

	return token, token != ""
}

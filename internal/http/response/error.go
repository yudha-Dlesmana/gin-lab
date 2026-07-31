package response

import (
	"errors"
	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/reqctx"
	"log/slog"

	"github.com/gin-gonic/gin"
)

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      apperror.Code `json:"code"`
	Message   string        `json:"message"`
	Details   any           `json:"details,omitempty"`
	RequestID string        `json:"request_id,omitempty"`
}

func Error(c *gin.Context, err error) {
	if err == nil {
		err = apperror.Internal(errors.New("response.Error called with nil error"))
	}
	appErr := apperror.From(err)
	status := appErr.HTTPStatus()
	ctx := c.Request.Context()

	if status >= 500 {
		slog.ErrorContext(ctx, "request failed",
			slog.String("code", string(appErr.Code)),
			slog.String("error", appErr.Error()),
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
		)
	}
	c.AbortWithStatusJSON(status, errorEnvelope{
		Error: errorBody{
			Code:      appErr.Code,
			Message:   appErr.Message,
			Details:   appErr.Details,
			RequestID: reqctx.RequestID(ctx),
		},
	})
}

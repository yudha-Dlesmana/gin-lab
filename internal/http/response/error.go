package response

import (
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/reqctx"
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

func TimeoutBody() string {
	body, err := json.Marshal(errorEnvelope{
		Error: errorBody{
			Code:    apperror.CodeDeadlineExceeded,
			Message: "request deadline exceeded",
		},
	})
	if err != nil {
		panic("response: marshaling the timeout envelope" + err.Error())
	}

	return string(body)
}

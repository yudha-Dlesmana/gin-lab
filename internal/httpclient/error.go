package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"gin-boilerplate/internal/apperror"
)

const maxBodyBytes = 4 << 10

type ResponseError struct {
	Method string
	URL    string
	Status int
	Body   string
}

func (e *ResponseError) Error() string {
	return fmt.Sprintf("%s %s: %d: %s", e.Method, e.URL, e.Status, e.Body)
}

func isDownstreamFailure(status int) bool {
	switch status {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests:
		return true
	default:
		return status >= http.StatusInternalServerError

	}
}

func isTransient(status int) bool {
	switch status {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func errorFor(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	drain(resp.Body)

	re := &ResponseError{
		Method: resp.Request.Method,
		URL:    resp.Request.URL.Redacted(),
		Status: resp.StatusCode,
		Body:   string(body),
	}

	if isDownstreamFailure(resp.StatusCode) {
		return apperror.Unavailable("upstream service is unavailable", re)
	}

	return apperror.Internal(re)
}

func mapTransportError(ctx context.Context, err error) error {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return apperror.DeadlineExceeded("request deadline exceeded", err)
	case ctx.Err() != nil:
		return apperror.Canceled("request canceled", err)
	}

	return apperror.Unavailable("upstream service is unavailable", err)
}

func drain(body io.Reader) {
	_, _ = io.Copy(io.Discard, body)
}

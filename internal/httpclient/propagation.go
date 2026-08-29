package httpclient

import (
	"net/http"

	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"
)

type requestIDTransport struct {
	next http.RoundTripper
}

func (t requestIDTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	id := reqctx.RequestID(req.Context())
	if id == "" {
		return t.next.RoundTrip(req)
	}

	clone := req.Clone(req.Context())
	clone.Header.Set(middleware.HeaderRequestID, id)

	return t.next.RoundTrip(clone)
}

package middleware

import (
	"context"
	"net/http"
	"time"

	"github.com/rs/xid"

	"gin-boilerplate/internal/http/reqctx"
	"gin-boilerplate/internal/http/response"
)

func Timeout(next http.Handler, d time.Duration) http.Handler {
	inner := http.TimeoutHandler(next, d, response.TimeoutBody())

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), d)
		defer cancel()
		r = r.WithContext(ctx)

		id := sanitizeID(r.Header.Get(HeaderRequestID))
		if id == "" {
			id = xid.New().String()
			r.Header.Set(HeaderRequestID, id)
		}
		w.Header().Set(HeaderRequestID, id)

		inner.ServeHTTP(&timeoutWriter{ResponseWriter: w, ctx: ctx}, r)
	})
}

type timeoutWriter struct {
	http.ResponseWriter
	ctx context.Context
}

func (w *timeoutWriter) WriteHeader(code int) {
	if code == http.StatusServiceUnavailable && reqctx.TimedOut(w.ctx) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.ResponseWriter.WriteHeader(http.StatusGatewayTimeout)

		return
	}

	w.ResponseWriter.WriteHeader(code)
}

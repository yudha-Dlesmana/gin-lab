//go:build testbridge

package httpclient

import (
	"net/http"
	"time"
)

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

const (
	MaxResponseBytes = maxResponseBytes
	MaxRetryAfter    = maxRetryAfter
)

func RetryAfter(value string) (time.Duration, bool) { return retryAfter(value) }

// RetryTransportSpec carries the fields of the unexported retryTransport, which
// a caller outside the package cannot name in a composite literal.
type RetryTransportSpec struct {
	Next        http.RoundTripper
	MaxAttempts int
	BaseDelay   time.Duration
	Timeout     time.Duration
}

// RetryTransport embeds the unexported transport so the tests reach both its
// RoundTrip, which is promoted, and its delay, which is not.
type RetryTransport struct{ retryTransport }

func NewRetryTransport(s RetryTransportSpec) RetryTransport {
	return RetryTransport{retryTransport{
		next:        s.Next,
		maxAttempts: s.MaxAttempts,
		baseDelay:   s.BaseDelay,
		timeout:     s.Timeout,
	}}
}

func (t RetryTransport) Delay(resp *http.Response, attempt int) time.Duration {
	return t.delay(resp, attempt)
}

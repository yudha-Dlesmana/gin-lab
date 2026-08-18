package httpclient

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	"github.com/sony/gobreaker/v2"
)

const maxRetryAfter = 30 * time.Second

type retryTransport struct {
	next        http.RoundTripper
	maxAttempts int
	baseDelay   time.Duration
	timeout     time.Duration
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelOnClose) Close() error {
	defer b.cancel()

	return b.ReadCloser.Close()
}

func (t retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(req.Context(), t.timeout)

		attemptReq := req.Clone(ctx)

		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				cancel()

				return nil, err
			}
			attemptReq.Body = body
		}

		resp, err := t.next.RoundTrip(attemptReq)
		last := attempt >= t.maxAttempts

		if last || !t.retryAble(req, resp, err) {
			return finish(resp, err, cancel)
		}

		delay, ok := t.nextDelay(req.Context(), resp, attempt)
		if !ok {
			return finish(resp, err, cancel)
		}

		if resp != nil {
			drain(resp.Body)
			_ = resp.Body.Close()
		}
		cancel()

		if err := sleep(req.Context(), delay); err != nil {
			return nil, err
		}
	}
}

func (t retryTransport) retryAble(req *http.Request, resp *http.Response, err error) bool {
	if req.Context().Err() != nil {
		return false
	}
	if !idempotent(req.Method) {
		return false
	}
	if err != nil {
		return !errors.Is(err, gobreaker.ErrOpenState) &&
			!errors.Is(err, gobreaker.ErrTooManyRequests)
	}

	return isTransient(resp.StatusCode)
}

func idempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut,
		http.MethodDelete, http.MethodOptions:
		return true
	default:
		return false
	}
}

func (t retryTransport) nextDelay(ctx context.Context, resp *http.Response, attempt int) (time.Duration, bool) {
	delay := t.delay(resp, attempt)

	deadline, ok := ctx.Deadline()
	if !ok {
		return delay, true
	}
	if time.Until(deadline) <= delay+t.timeout {
		return 0, false
	}

	return delay, true
}

func (t retryTransport) delay(resp *http.Response, attempt int) time.Duration {
	if resp != nil {
		if d, ok := retryAfter(resp.Header.Get("Retry-After")); ok {
			return d
		}
	}

	backoff := t.baseDelay << (attempt - 1)
	half := backoff / 2

	return half + time.Duration(rand.Int64N(int64(half)+1))
}

func retryAfter(value string) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(value); err == nil {
		if secs < 0 {
			return 0, false
		}
		return min(time.Duration(secs)*time.Second, maxRetryAfter), true
	}
	if at, err := http.ParseTime(value); err == nil {
		if d := time.Until(at); d > 0 {
			return min(d, maxRetryAfter), true
		}
	}

	return 0, false
}

func finish(resp *http.Response, err error, cancel context.CancelFunc) (*http.Response, error) {
	if resp == nil {
		cancel()

		return nil, err
	}
	resp.Body = cancelOnClose{ReadCloser: resp.Body, cancel: cancel}

	return resp, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

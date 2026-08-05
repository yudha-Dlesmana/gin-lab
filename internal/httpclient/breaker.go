package httpclient

import (
	"errors"
	"gin-boilerplate/internal/config"
	"net/http"

	"github.com/sony/gobreaker/v2"
)

var errDownstreamFailure = errors.New("downstream failure")

type breakerTransport struct {
	next http.RoundTripper
	cb   *gobreaker.CircuitBreaker[*http.Response]
}

func newBreaker(name string, cfg config.OutboundConfig) *gobreaker.CircuitBreaker[*http.Response] {

	return gobreaker.NewCircuitBreaker[*http.Response](gobreaker.Settings{
		Name:    name,
		Timeout: cfg.BreakerReset,
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			return counts.ConsecutiveFailures >= cfg.BreakerFailures
		},
	})
}

func (t breakerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.cb.Execute(func() (*http.Response, error) {
		resp, err := t.next.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		if isDownstreamFailure(resp.StatusCode) {
			return resp, errDownstreamFailure
		}
		return resp, nil
	})

	if errors.Is(err, errDownstreamFailure) {
		return resp, nil
	}

	return resp, err
}

package httpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
	"io"
	"net/http"
	"net/url"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

type Client struct {
	http    *http.Client
	baseURL string
}

func New(cfg config.OutboundConfig, baseURL string) *Client {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.MaxIdleConnsPerHost = base.MaxIdleConns

	var rt http.RoundTripper = otelhttp.NewTransport(base)
	rt = requestIDTransport{next: rt}
	rt = breakerTransport{next: rt, cb: newBreaker(baseURL, cfg)}
	rt = retryTransport{
		next:        rt,
		maxAttempts: cfg.MaxAttempts,
		baseDelay:   cfg.RetryBaseDelay,
		timeout:     cfg.Timeout,
	}

	return &Client{
		http: &http.Client{
			Transport: rt,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL: baseURL,
	}
}

func (c *Client) JSON(ctx context.Context, method, path string, in, out any) error {
	target, err := url.JoinPath(c.baseURL, path)
	if err != nil {
		return apperror.Internal(err)
	}

	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return apperror.Internal(err)
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return apperror.Internal(err)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return mapTransportError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusMultipleChoices {
		return errorFor(resp)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		drain(resp.Body)

		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return apperror.Internal(fmt.Errorf("decode %s %s: %w", method, target, err))
	}

	return nil
}

func (c *Client) Close() error {
	c.http.CloseIdleConnections()

	return nil
}

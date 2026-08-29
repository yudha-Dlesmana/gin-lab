package httpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
)

const maxResponseBytes = 4 << 20

type Client struct {
	http    *http.Client
	baseURL string
}

type Request struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header

	Body any
	Out  any
}

type Result struct {
	Status int
	Header http.Header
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

func (c *Client) Do(ctx context.Context, r Request) (Result, error) {
	target, err := url.JoinPath(c.baseURL, r.Path)
	if err != nil {
		return Result{}, apperror.Internal(err)
	}

	if len(r.Query) > 0 {
		target += "?" + r.Query.Encode()
	}

	var body io.Reader
	if r.Body != nil {
		raw, err := json.Marshal(r.Body)
		if err != nil {
			return Result{}, apperror.Internal(err)
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		return Result{}, apperror.Internal(err)
	}
	for k, values := range r.Header {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Accept", "application/json")
	if r.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return Result{}, mapTransportError(ctx, err)
	}
	defer resp.Body.Close()

	res := Result{Status: resp.StatusCode, Header: resp.Header}

	if resp.StatusCode >= http.StatusMultipleChoices {
		return res, errorFor(resp)
	}
	if r.Out == nil || resp.StatusCode == http.StatusNoContent {
		drain(resp.Body)

		return res, nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(r.Out); err != nil {
		return res, apperror.Internal(fmt.Errorf("decode %s %s: %w", r.Method, target, err))
	}

	return res, nil

}

func (c *Client) JSON(ctx context.Context, method, path string, in, out any) error {
	_, err := c.Do(ctx, Request{Method: method, Path: path, Body: in, Out: out})

	return err
}

func (c *Client) Close() error {
	c.http.CloseIdleConnections()

	return nil
}

package example_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gin-boilerplate/internal/config"
	. "gin-boilerplate/internal/example"
	"gin-boilerplate/internal/httpclient"
)

func settlementServer(t *testing.T, status int) (*Gateway, chan *http.Request) {
	t.Helper()

	seen := make(chan *http.Request, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		r.Header.Set("X-Decoded-Request-Id", body["request_id"].(string))
		seen <- r
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)

	client := httpclient.New(config.OutboundConfig{
		Timeout:         time.Second,
		MaxAttempts:     1,
		RetryBaseDelay:  10 * time.Millisecond,
		BreakerFailures: 100,
		BreakerReset:    time.Second,
	}, srv.URL)
	t.Cleanup(func() { _ = client.Close() })

	return NewGateway(client), seen
}

func TestSettleSendsAPutKeyedByTheIdempotencyKey(t *testing.T) {
	gw, seen := settlementServer(t, http.StatusOK)

	if err := gw.Settle(context.Background(), "key-1", SettlementFor("r1", "u1", 300000, "IDR")); err != nil {
		t.Fatalf("Settle = %v", err)
	}

	r := <-seen
	if r.Method != http.MethodPut {
		t.Errorf("method = %s, want PUT: httpclient only retries idempotent methods", r.Method)
	}
	if r.URL.Path != "/settlements/key-1" {
		t.Errorf("path = %s, want /settlements/key-1", r.URL.Path)
	}
	if got := r.Header.Get("X-Decoded-Request-Id"); got != "r1" {
		t.Errorf("body request_id = %q, want r1", got)
	}
}

func TestSettleClassifiesTheAnswer(t *testing.T) {
	cases := map[int]bool{
		http.StatusBadRequest:          true,
		http.StatusNotFound:            true,
		http.StatusConflict:            true,
		http.StatusUnprocessableEntity: true,
		http.StatusRequestTimeout:      false,
		http.StatusTooManyRequests:     false,
		http.StatusInternalServerError: false,
		http.StatusServiceUnavailable:  false,
	}
	for status, permanent := range cases {
		t.Run(http.StatusText(status), func(t *testing.T) {
			gw, _ := settlementServer(t, status)

			err := gw.Settle(context.Background(), "k", SettlementFor("r1", "u1", 1, "IDR"))

			if err == nil {
				t.Fatalf("Settle against %d = nil, want an error", status)
			}
			if got := errors.Is(err, ErrSettlementRejected); got != permanent {
				t.Errorf("rejected = %v, want %v: a permanent refusal compensates the request, "+
					"anything else must be retried by the broker", got, permanent)
			}
		})
	}
}

func TestRejectedLeavesSuccessAndRedirectsAlone(t *testing.T) {
	for _, s := range []int{http.StatusOK, http.StatusNoContent, http.StatusFound} {
		if Rejected(s) {
			t.Errorf("Rejected(%d) = true", s)
		}
	}
}

package example_test

import (
	"context"
	"errors"
	"testing"

	. "gin-boilerplate/internal/example"
	"gin-boilerplate/internal/messaging"
)

func TestAnUnreadableEventIsNeverRetried(t *testing.T) {
	h := NewEventHandler(nil)

	cases := map[string]struct {
		handle func(context.Context, messaging.Message) error
		body   string
	}{
		"created, not json":        {h.RequestCreated, "not json"},
		"created, no request_id":   {h.RequestCreated, `{"idempotency_key":"k"}`},
		"created, no key":          {h.RequestCreated, `{"request_id":"r1"}`},
		"cancelled, not json":      {h.RequestCancelled, "not json"},
		"cancelled, no request_id": {h.RequestCancelled, `{"lines":[]}`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := c.handle(context.Background(), messaging.Message{RoutingKey: "request.x", Body: []byte(c.body)})

			if !errors.Is(err, messaging.ErrPermanent) {
				t.Errorf("err = %v, want ErrPermanent: without it the broker retries a message "+
					"that can never succeed until MaxAttempts runs out", err)
			}
		})
	}
}

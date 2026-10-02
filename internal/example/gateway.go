package example

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"gin-boilerplate/internal/httpclient"
)

var errSettlementRejected = errors.New("settlement rejected")

type settlementRequest struct {
	RequestID   string `json:"request_id"`
	Requester   string `json:"requester"`
	AmountCents int64  `json:"amount_cents"`
	Currency    string `json:"currency"`
}

type Gateway struct {
	client *httpclient.Client
}

func NewGateway(
	client *httpclient.Client,
) *Gateway {
	return &Gateway{client: client}
}

func (g *Gateway) Settle(
	ctx context.Context,
	key string,
	body settlementRequest,
) error {
	err := g.client.JSON(ctx, http.MethodPut, "/settlements/"+key, body, nil)

	var re *httpclient.ResponseError
	if errors.As(err, &re) && rejected(re.Status) {
		return fmt.Errorf("%w: %w", errSettlementRejected, err)
	}

	return err
}

func rejected(
	status int,
) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	default:
		return status >= http.StatusBadRequest && status < http.StatusInternalServerError
	}

}

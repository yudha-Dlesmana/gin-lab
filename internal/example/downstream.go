package example

import (
	"context"
	"gin-boilerplate/internal/httpclient"
	"net/http"
)

type Downstream struct {
	client *httpclient.Client
}

func NewDownstream(c *httpclient.Client) *Downstream {
	return &Downstream{client: c}
}

type peerEnvelope struct {
	Meta struct {
		Total int64 `json:"total"`
	} `json:"meta"`
}

func (d *Downstream) CounterPeers(ctx context.Context) (int64, error) {
	var out peerEnvelope
	if err := d.client.JSON(ctx, http.MethodGet, "/examples", nil, &out); err != nil {
		return 0, err
	}

	return out.Meta.Total, nil
}

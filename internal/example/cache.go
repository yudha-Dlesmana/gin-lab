package example

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	claimTTL   = 24 * time.Hour
	requestTTL = 5 * time.Minute
)

type Cache struct {
	rdb       *redis.Client
	namespace string
	degraded  atomic.Bool
}

func NewCache(
	rdb *redis.Client,
	namespace string,
) *Cache {
	return &Cache{
		rdb:       rdb,
		namespace: namespace,
	}
}

func (c *Cache) Claim(
	ctx context.Context,
	requester, key, id string,
) (string, bool, error) {
	if c.rdb == nil {
		return id, true, nil
	}

	k := c.claimKey(requester, key)
	ok, err := c.rdb.SetNX(ctx, k, id, claimTTL).Result()
	if err != nil {
		return "", false, err
	}
	if ok {
		return id, true, nil
	}

	existing, err := c.rdb.Get(ctx, k).Result()
	if err != nil {
		return "", false, err
	}
	if existing == id {
		return id, true, nil
	}

	return existing, false, nil
}

func (c *Cache) Release(
	ctx context.Context,
	requester, key string,
) {
	if c.rdb == nil {
		return
	}

	ctx = context.WithoutCancel(ctx)
	c.observer(ctx, c.rdb.Del(ctx, c.claimKey(requester, key)).Err())
}

func (c *Cache) Request(
	ctx context.Context,
	id string,
) (Request, bool) {
	if c.rdb == nil {
		return Request{}, false
	}

	raw, err := c.rdb.Get(ctx, c.requestKey(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		c.observer(ctx, nil)
		return Request{}, false
	}
	if c.observer(ctx, err) {
		return Request{}, false
	}

	var req Request
	if err := json.Unmarshal(raw, &req); err != nil {
		slog.WarnContext(ctx, "cached request is unreadable, falling back to the database",
			slog.String("error", err.Error()),
		)
		return Request{}, false
	}

	return req, true
}

func (c *Cache) SetRequest(
	ctx context.Context,
	req Request,
) {
	if c.rdb == nil {
		return
	}

	raw, err := json.Marshal(req)
	if err != nil {
		slog.WarnContext(ctx, "encoding a request for the cache failed",
			slog.String("error", err.Error()),
		)
		return
	}

	c.observer(ctx, c.rdb.Set(ctx, c.requestKey(req.ID), raw, requestTTL).Err())
}

func (c *Cache) DropRequest(
	ctx context.Context,
	id string,
) {
	if c.rdb == nil {
		return
	}

	c.observer(ctx, c.rdb.Del(ctx, c.requestKey(id)).Err())
}

func (c *Cache) observer(
	ctx context.Context,
	err error,
) bool {
	if err == nil {
		if c.degraded.Swap(false) {
			slog.InfoContext(ctx, "request cache recovered")
		}
		return false
	}

	if !c.degraded.Swap(true) {
		slog.WarnContext(ctx, "request cache unavailable, falling back to the database",
			slog.String("error", err.Error()),
		)
	}

	return true
}

func (c *Cache) claimKey(
	requester, key string,
) string {
	return c.namespace + ":idempotency:" + requester + ":" + key
}

func (c *Cache) requestKey(
	id string,
) string {
	return c.namespace + ":request:" + id
}

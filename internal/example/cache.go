package example

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

const cacheTTL = 5 * time.Minute

type Cache struct {
	rdb    *redis.Client
	prefix string
}

func NewCache(rdb *redis.Client, prefix string) *Cache {
	return &Cache{rdb: rdb, prefix: prefix}
}

func (c *Cache) Key(
	id string,
) string {
	return c.prefix + ":example:" + id
}

func (c *Cache) Get(
	ctx context.Context,
	id string,
) (Example, bool) {
	raw, err := c.rdb.Get(ctx, c.Key(id)).Bytes()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			slog.WarnContext(ctx, "cache read failed", slog.String("error", err.Error()))
		}
		return Example{}, false
	}
	var e Example
	if err := json.Unmarshal(raw, &e); err != nil {
		slog.WarnContext(ctx, "cache decode failed", slog.String("error", err.Error()))
		return Example{}, false
	}

	return e, true
}

func (c *Cache) Set(
	ctx context.Context,
	e Example,
) {
	raw, err := json.Marshal(e)
	if err != nil {
		return
	}
	if err := c.rdb.Set(ctx, c.Key(e.ID), raw, cacheTTL).Err(); err != nil {
		slog.WarnContext(ctx, "cache write failed", slog.String("error", err.Error()))
	}
}

func (c *Cache) Delete(
	ctx context.Context,
	id string,
) {
	if err := c.rdb.Del(ctx, c.Key(id)).Err(); err != nil {
		slog.WarnContext(ctx, "cache invalidate failed", slog.String("error", err.Error()))
	}
}

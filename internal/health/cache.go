package health

import (
	"context"

	"github.com/redis/go-redis/v9"
)

type HealthRedis struct {
	client *redis.Client
}

func NewHealthRedis(client *redis.Client) *HealthRedis {
	return &HealthRedis{client: client}
}

func (r *HealthRedis) Name() string {
	return "redis"
}

func (r *HealthRedis) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

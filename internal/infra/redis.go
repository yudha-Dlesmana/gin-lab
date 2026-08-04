package infra

import (
	"context"
	"gin-boilerplate/internal/config"

	"github.com/redis/go-redis/extra/redisotel/v9"
	"github.com/redis/go-redis/v9"
)

func NewRedis(ctx context.Context, c config.RedisConfig) (*redis.Client, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     c.Addr(),
		Password: c.Password.Reveal(),
		DB:       c.Db,
	})

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, err
	}

	if err := redisotel.InstrumentTracing(client,
		redisotel.WithCallerEnabled(false),
	); err != nil {
		_ = client.Close()
		return nil, err
	}

	return client, nil
}

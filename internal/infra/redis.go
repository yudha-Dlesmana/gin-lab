package infra

import (
	"context"

	"github.com/redis/go-redis/extra/redisotel/v9"
	"github.com/redis/go-redis/v9"

	"gin-boilerplate/internal/config"
)

var redisTracingOptions = []redisotel.TracingOption{
	redisotel.WithCallerEnabled(false),
	redisotel.WithDBStatement(false),
}

func NewRedis(ctx context.Context, c config.RedisConfig) (*redis.Client, error) {
	client := redis.NewClient(&redis.Options{
		Addr:          c.Addr(),
		Password:      c.Password.Reveal(),
		DB:            c.Db,
		DialTimeout:   c.DialTimeout,
		ReadTimeout:   c.ReadTimeout,
		WriteTimeout:  c.WriteTimeout,
		PoolSize:      c.PoolSize,
		DialerRetries: 1,
		MaxRetries:    1,
	})

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, err
	}

	if err := redisotel.InstrumentTracing(client,
		redisTracingOptions...,
	); err != nil {
		_ = client.Close()
		return nil, err
	}

	return client, nil
}

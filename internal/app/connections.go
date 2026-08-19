package app

import (
	"context"
	"database/sql"
	"fmt"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/infra"

	"github.com/minio/minio-go/v7"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type connections struct {
	gorm   *gorm.DB
	sql    *sql.DB
	redis  *redis.Client
	minio  *minio.Client
	rabbit *amqp.Connection
}

func (a *App) connect(
	ctx context.Context,
	cfg config.Config,
) (*connections, error) {
	gormDB, err := infra.NewPostgres(ctx, cfg.Postgres)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		return nil, fmt.Errorf("connect sql.DB: %w", err)
	}
	a.closers = append(a.closers, sqlDB.Close)

	rdb, err := infra.NewRedis(ctx, cfg.Redis)
	if err != nil {
		return nil, fmt.Errorf("connect redis: %w", err)
	}
	a.closers = append(a.closers, rdb.Close)

	var rabbit *amqp.Connection
	if cfg.RabbitMQ.Enabled {
		rabbit, err = infra.NewRabbit(ctx, cfg.RabbitMQ)
		if err != nil {
			return nil, fmt.Errorf("connect rabbitmq: %w", err)
		}
		a.closers = append(a.closers, rabbit.Close)
	}

	mc, err := infra.NewMinio(ctx, cfg.Minio)
	if err != nil {
		return nil, fmt.Errorf("connect minio: %w", err)
	}

	return &connections{
		gorm:   gormDB,
		sql:    sqlDB,
		redis:  rdb,
		minio:  mc,
		rabbit: rabbit,
	}, nil
}

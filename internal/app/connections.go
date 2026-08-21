package app

import (
	"context"
	"database/sql"
	"fmt"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/infra"
	"gin-boilerplate/internal/messaging"

	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type connections struct {
	gorm   *gorm.DB
	sql    *sql.DB
	redis  *redis.Client
	minio  *minio.Client
	rabbit *messaging.Conn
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

	var rdb *redis.Client
	if cfg.Redis.Enabled {
		rdb, err := infra.NewRedis(ctx, cfg.Redis)
		if err != nil {
			return nil, fmt.Errorf("connect redis: %w", err)
		}
		a.closers = append(a.closers, rdb.Close)
	}

	var rabbit *messaging.Conn
	if cfg.RabbitMQ.Enabled {
		rabbit = messaging.New(messaging.Options{
			Dial: func(ctx context.Context) (messaging.Connection, error) {
				return infra.NewRabbit(ctx, cfg.RabbitMQ)
			},
			Declare:   messaging.Topology(cfg.RabbitMQ),
			BaseDelay: cfg.RabbitMQ.ReconnectBaseDelay,
			MaxDelay:  cfg.RabbitMQ.ReconnectMaxDelay,
		})
		if err := rabbit.Start(ctx); err != nil {
			return nil, fmt.Errorf("connect rabbitmq: %w", err)
		}
		a.closers = append(a.closers, rabbit.Close)
	}

	var mc *minio.Client
	if cfg.Minio.Enabled {
		mc, err = infra.NewMinio(ctx, cfg.Minio)
		if err != nil {
			return nil, fmt.Errorf("connect minio: %w", err)
		}
	}

	return &connections{
		gorm:   gormDB,
		sql:    sqlDB,
		redis:  rdb,
		minio:  mc,
		rabbit: rabbit,
	}, nil
}

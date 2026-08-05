package infra

import (
	"context"
	"fmt"
	"gin-boilerplate/internal/config"
	"log/slog"
	"time"

	"github.com/uptrace/opentelemetry-go-extra/otelgorm"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func NewPostgres(ctx context.Context, c config.PostgresConfig) (*gorm.DB, error) {
	db, err := gorm.Open(
		postgres.Open(c.DSN()),
		&gorm.Config{
			Logger: logger.New(gormWrite{}, logger.Config{
				SlowThreshold:             200 * time.Millisecond,
				LogLevel:                  logger.Warn,
				IgnoreRecordNotFoundError: true,
				ParameterizedQueries:      true,
			}),
		},
	)
	if err != nil {
		return nil, err
	}

	if err := db.Use(otelgorm.NewPlugin(
		otelgorm.WithDBName(c.Name),
		otelgorm.WithoutQueryVariables(),
		otelgorm.WithoutMetrics(),
	)); err != nil {
		return nil, err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(c.MaxOpenConnections)
	sqlDB.SetMaxIdleConns(c.MaxIdleConnections)
	sqlDB.SetConnMaxLifetime(c.ConnectionMaxLifeTime)

	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	return db, nil
}

type gormWrite struct{}

func (gormWrite) Printf(format string, args ...any) {
	slog.Warn("gorm", slog.String("message", fmt.Sprintf(format, args...)))
}

package infra

import (
	"context"
	"gin-boilerplate/internal/config"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func NewPostgres(ctx context.Context, c config.PostgresConfig) (*gorm.DB, error) {
	db, err := gorm.Open(
		postgres.Open(c.DSN()),
		&gorm.Config{},
	)
	if err != nil {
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

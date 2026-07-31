package health

import (
	"context"
	"database/sql"
)

type PostgresChecker struct {
	db *sql.DB
}

func NewPostgresChecker(db *sql.DB) *PostgresChecker {
	return &PostgresChecker{db: db}
}

func (r *PostgresChecker) Name() string {
	return "postgres"
}

func (r *PostgresChecker) Ping(ctx context.Context) error {
	return r.db.PingContext(ctx)
}

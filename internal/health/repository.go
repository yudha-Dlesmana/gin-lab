package health

import (
	"context"
	"database/sql"
)

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Name() string {
	return "postgres"
}

func (r *Repository) Ping(ctx context.Context) error {
	return r.db.PingContext(ctx)
}

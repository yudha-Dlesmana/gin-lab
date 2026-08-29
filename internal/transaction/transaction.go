package transaction

import (
	"context"

	"gorm.io/gorm"
)

type txKey struct{}

type Tx struct {
	db *gorm.DB
}

func NewTx(db *gorm.DB) Tx {
	return Tx{db: db}
}

func (t Tx) Run(ctx context.Context, fn func(context.Context) error) error {
	return t.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}

func Conn(ctx context.Context, fallback *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return fallback.WithContext(ctx)
}

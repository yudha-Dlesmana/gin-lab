package example

import (
	"context"
	"errors"
	"gin-boilerplate/internal/infra"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/xid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrNotFound      = errors.New("example not found")
	ErrUsernameTaken = errors.New("username already taken")
)

const uniqueViolation = "23505"

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}
func (r *Repository) conn(ctx context.Context) *gorm.DB {
	return infra.Conn(ctx, r.db)
}

func (r *Repository) Create(ctx context.Context, e *Example) error {
	e.ID = xid.New().String()

	if err := r.conn(ctx).Create(e).Error; err != nil {
		return translate(err)
	}
	return nil
}

func (r *Repository) FindByID(ctx context.Context, id string) (Example, error) {
	var e Example
	if err := r.conn(ctx).First(&e, "id = ?", id).Error; err != nil {
		return Example{}, translate(err)
	}
	return e, nil
}

func (r *Repository) List(ctx context.Context, offset, limit int) ([]Example, int64, error) {
	db := r.conn(ctx).Model(&Example{}).Session(&gorm.Session{})

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, translate(err)
	}
	if total == 0 {
		return []Example{}, 0, nil
	}

	examples := make([]Example, 0, limit)
	if err := db.Order("id DESC").Offset(offset).Limit(limit).
		Find(&examples).
		Error; err != nil {
		return nil, 0, translate(err)
	}
	return examples, total, nil
}

func (r *Repository) Update(ctx context.Context, id, username string) (Example, error) {
	res := r.conn(ctx).Model(&Example{}).
		Where("id = ?", id).
		Update("username", username)
	if res.Error != nil {
		return Example{}, translate(res.Error)
	}
	if res.RowsAffected == 0 {
		return Example{}, ErrNotFound
	}
	return r.FindByID(ctx, id)
}

func (r *Repository) SetAvaKey(ctx context.Context, id, key string) error {
	res := r.conn(ctx).Model(&Example{}).
		Where("id = ?", id).
		Update("ava_key", key)
	if res.Error != nil {
		return translate(res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *Repository) Delete(ctx context.Context, id string) (Example, error) {
	var e Example
	res := r.conn(ctx).
		Clauses(clause.Returning{}).
		Delete(&e, "id = ?", id)
	if res.Error != nil {
		return Example{}, translate(res.Error)
	}
	if res.RowsAffected == 0 {
		return Example{}, ErrNotFound
	}
	return e, nil
}

func translate(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrUsernameTaken
	}
	return err
}

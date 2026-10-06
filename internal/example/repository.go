package example

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/transaction"
)

const requestKeyIndex = "requests_requester_idempotency_key_uniq"

var errKeyTaken = errors.New("idempotency key is taken")

type Repository struct {
	db *gorm.DB
}

func NewRepository(
	db *gorm.DB,
) *Repository {
	return &Repository{db: db}
}

func (r *Repository) conn(
	ctx context.Context,
	model any,
) *gorm.DB {
	return transaction.Conn(ctx, r.db).Model(model)
}

func (r *Repository) ListResources(
	ctx context.Context,
	tier ResourceTier,
	limit, offset int,
) ([]Resource, int64, error) {
	model := &Resource{}
	var result []Resource
	query := r.conn(ctx, model)

	if tier != "" {
		query = query.Where("tier = ?", tier)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	err := query.Order("code").Limit(limit).Offset(offset).Find(&result).Error

	return result, total, err
}

func (r *Repository) FindResource(
	ctx context.Context,
	code string,
) (Resource, error) {
	model := &Resource{}
	var result Resource
	query := r.conn(ctx, model)

	err := query.First(&result, "code = ?", code).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Resource{}, apperror.NotFound("resource not found")
	}

	return result, err
}

func (r *Repository) Reserve(
	ctx context.Context,
	code string, qty int32,
) (Resource, error) {
	model := &Resource{}
	query := r.conn(ctx, model)

	res := query.
		Clauses(clause.Returning{}).
		Where("code = ? AND available >= ?", code, qty).
		Update("available", gorm.Expr("available - ?", qty))
	if res.Error != nil {
		return Resource{}, res.Error
	}
	if res.RowsAffected == 0 {
		return Resource{}, apperror.Conflict("resource " + code + " is unknown or does not have enough available")
	}

	return *model, nil
}

func (r *Repository) CreateRequest(
	ctx context.Context,
	req *Request,
) error {
	modelRequest := &Request{}

	err := r.conn(ctx, modelRequest).
		Omit(clause.Associations).
		Create(req).
		Error
	if isUniqueViolation(err, requestKeyIndex) {
		return errKeyTaken
	}

	return err
}

func (r *Repository) CompleteRequest(
	ctx context.Context,
	req *Request,
) error {
	modelRequest := &Request{}
	modelRequestLine := &RequestLine{}

	if err := r.conn(ctx, modelRequest).
		Where("id = ?", req.ID).
		Update("amount_cents", req.AmountCents).
		Error; err != nil {
		return err
	}

	for i := range req.RequestLines {
		req.RequestLines[i].RequestID = req.ID
	}

	if err := r.conn(ctx, modelRequestLine).
		Omit(clause.Associations).
		Create(&req.RequestLines).
		Error; err != nil {
		return err
	}

	return nil
}

func (r *Repository) ListRequests(
	ctx context.Context,
	requester string,
	limit, offset int,
) ([]Request, int64, error) {
	model := &Request{}
	var result []Request
	query := r.conn(ctx, model).Where("requester = ?", requester)

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	err := query.
		Preload("RequestLines", func(db *gorm.DB) *gorm.DB {
			return db.Order("id")
		}).
		Order("created_at DESC, id DESC").
		Limit(limit).Offset(offset).
		Find(&result).Error

	return result, total, err
}

func (r *Repository) FindRequest(
	ctx context.Context,
	id string,
) (Request, error) {
	model := &Request{}
	var result Request
	query := r.conn(ctx, model)

	err := query.
		Preload("RequestLines", func(db *gorm.DB) *gorm.DB {
			return db.Order("id")
		}).
		First(&result, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Request{}, apperror.NotFound("request not found")
	}

	return result, err
}

func (r *Repository) FindRequestByKey(
	ctx context.Context,
	requester, key string,
) (Request, error) {
	model := &Request{}
	var result Request
	query := r.conn(ctx, model)
	err := query.
		Preload("RequestLines", func(db *gorm.DB) *gorm.DB {
			return db.Order("id")
		}).
		Where("requester = ? AND idempotency_key = ? AND idempotency_key <> ''", requester, key).
		Take(&result).
		Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Request{}, apperror.NotFound("request not found")
	}
	return result, err
}

func (r *Repository) MarkStatus(
	ctx context.Context,
	id string,
	from, to RequestStatus,
) (bool, error) {
	model := &Request{}
	query := r.conn(ctx, model)

	res := query.
		Where("id = ? AND STATUS = ?", id, from).
		Update("status", to)

	return res.RowsAffected == 1, res.Error

}

func (r *Repository) Release(
	ctx context.Context,
	lines []RequestLine,
) error {
	for _, l := range sortedByCode(lines) {
		model := &Resource{}
		query := r.conn(ctx, model)

		err := query.
			Where("code = ?", l.ResourceCode).
			Update("available", gorm.Expr("available + ?", l.Qty)).Error
		if err != nil {
			return err
		}
	}

	return nil
}

func (r *Repository) SetReceipt(
	ctx context.Context,
	id, key string,
) error {
	model := &Request{}
	query := r.conn(ctx, model)

	return query.Where("id = ?", id).Update("receipt_key", key).Error
}

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}

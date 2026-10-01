package example

import (
	"context"

	"github.com/rs/xid"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/transaction"
)

type Service struct {
	repo  *Repository
	tx    transaction.Tx
	cache *Cache
}

func NewService(
	repo *Repository,
	tx transaction.Tx,
	cache *Cache,
) *Service {
	return &Service{
		repo:  repo,
		tx:    tx,
		cache: cache,
	}
}

func (s *Service) ListResources(
	ctx context.Context,
	q listResourcesQuery,
) ([]Resource, int64, error) {
	return s.repo.ListResources(ctx, q.Tier, q.limit(), q.offset())
}

func (s *Service) GetResource(
	ctx context.Context,
	code string,
) (Resource, error) {
	return s.repo.FindResource(ctx, code)
}

func (s *Service) CreateRequest(
	ctx context.Context,
	requester, key string,
	lines []lineQty,
) (Request, bool, error) {
	id, claimed, err := s.cache.Claim(ctx, requester, key, xid.New().String())
	if err != nil {
		return Request{}, false, apperror.Unavailable("idempotency store is unavailable", err)
	}
	if !claimed {
		req, err := s.repo.FindRequest(ctx, id)
		if apperror.IsCode(err, apperror.CodeNotFound) {
			return Request{}, false, apperror.Conflict("a request with this idempotency-Key is still being processed")
		}
		if err != nil {
			return Request{}, false, err
		}

		return req, true, nil
	}

	req := Request{
		ID:        id,
		Requester: requester,
		Status:    RequestStatusPending,
		Currency:  currency,
	}

	err = s.tx.Run(ctx, func(ctx context.Context) error {
		for _, l := range mergeLines(lines) {
			res, err := s.repo.Reserve(ctx, l.code, l.qty)
			if err != nil {
				return err
			}
			req.RequestLines = append(req.RequestLines, newLine(res, l.qty))
		}
		req.AmountCents = requestTotal(req.RequestLines)

		return s.repo.CreateRequest(ctx, &req)
	})
	if err != nil {
		s.cache.Release(ctx, requester, key)
		return Request{}, false, err
	}

	s.cache.SetRequest(ctx, req)

	return req, false, nil
}

func (s *Service) ListRequests(
	ctx context.Context,
	requester string,
	q listRequestsQuery,
) ([]Request, int64, error) {
	return s.repo.ListRequests(ctx, requester, q.limit(), q.offset())
}

func (s *Service) GetRequest(
	ctx context.Context,
	id, requester string,
) (Request, error) {
	req, hit := s.cache.Request(ctx, id)
	if !hit {
		var err error
		req, err = s.repo.FindRequest(ctx, id)
		if err != nil {
			return Request{}, err
		}
		s.cache.SetRequest(ctx, req)
	}

	if req.Requester != requester {
		return Request{}, apperror.NotFound("request not found")
	}

	return req, nil
}

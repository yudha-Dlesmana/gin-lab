package example

import (
	"context"

	"github.com/rs/xid"

	"gin-boilerplate/internal/apperror"
)

type Service struct {
	repo *Repository
}

func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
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
	requester string, lines []lineQty,
) (Request, error) {
	req := Request{
		ID:        xid.New().String(),
		Requester: requester,
		Status:    RequestStatusPending,
		Currency:  currency,
	}

	for _, l := range mergeLines(lines) {
		res, err := s.repo.Reserve(ctx, l.code, l.qty)
		if err != nil {
			return Request{}, err
		}
		req.RequestLines = append(req.RequestLines, newLine(res, l.qty))
	}
	req.AmountCents = requestTotal(req.RequestLines)

	if err := s.repo.CreateRequest(ctx, &req); err != nil {
		return Request{}, err
	}

	return req, nil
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
	req, err := s.repo.FindRequest(ctx, id)
	if err != nil {
		return Request{}, err
	}
	if req.Requester != requester {
		return Request{}, apperror.NotFound("request not found")
	}

	return req, nil
}

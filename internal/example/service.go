package example

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/rs/xid"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/messaging"
	"gin-boilerplate/internal/transaction"
)

const receiptURLTTL = 15 * time.Minute

type Service struct {
	repo        *Repository
	tx          transaction.Tx
	cache       *Cache
	publisher   *messaging.Publisher
	gateway     *Gateway
	noPublisher sync.Once
	noGateway   sync.Once
	storage     *Storage
}

func NewService(
	repo *Repository,
	tx transaction.Tx,
	cache *Cache,
	publisher *messaging.Publisher,
	gateway *Gateway,
	storage *Storage,
) *Service {
	return &Service{
		repo:      repo,
		tx:        tx,
		cache:     cache,
		publisher: publisher,
		gateway:   gateway,
		storage:   storage,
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
	s.publish(ctx, RoutingRequestCreated, newRequestCreated(req, key))

	return req, false, nil
}

func (s *Service) ProcessCreated(
	ctx context.Context,
	e requestCreated,
) error {
	req, err := s.repo.FindRequest(ctx, e.RequestID)
	if err != nil {
		return err
	}
	if req.Status != RequestStatusPending {
		return nil
	}
	if s.gateway == nil {
		s.noGateway.Do(func() {
			slog.WarnContext(ctx, "settlement is not configured, request stay pending")
		})
		return nil
	}
	err = s.gateway.Settle(ctx, e.IdempotencyKey, settlementRequest{
		RequestID:   req.ID,
		Requester:   req.Requester,
		AmountCents: req.AmountCents,
		Currency:    req.Currency,
	})

	switch {
	case err == nil:
		_, err = s.repo.MarkStatus(ctx, req.ID, RequestStatusPending, RequestStatusSettled)
	case errors.Is(err, errSettlementRejected):
		slog.WarnContext(ctx, "settlement rejected the request, releasing its stock",
			slog.String("example_request_id", req.ID),
			slog.String("error", err.Error()))
		err = s.fail(ctx, req)
	}
	if err != nil {
		return err
	}

	s.cache.DropRequest(ctx, req.ID)

	return nil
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

func (s *Service) UploadReceipt(
	ctx context.Context,
	id, requester string,
	body io.Reader,
	size int64,
	contentType string,
) (string, time.Time, error) {
	req, err := s.GetRequest(ctx, id, requester)
	if err != nil {
		return "", time.Time{}, err
	}

	key := receiptKey(req.ID)
	if err := s.storage.Put(ctx, key, body, size, contentType); err != nil {
		return "", time.Time{}, apperror.Unavailable("receipt storage is unavailable", err)
	}
	if err := s.repo.SetReceipt(ctx, req.ID, key); err != nil {
		return "", time.Time{}, err
	}
	s.cache.DropRequest(ctx, req.ID)

	url, err := s.storage.URL(ctx, key, receiptURLTTL)
	if err != nil {
		return "", time.Time{}, apperror.Unavailable("receipt storage is unavailable", err)
	}

	return url, time.Now().Add(receiptURLTTL), nil
}

func (s *Service) CancelRequest(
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
	if !req.cancellable() {
		return Request{}, apperror.Conflict("only a pending request can be cancelled")
	}

	err = s.tx.Run(ctx, func(ctx context.Context) error {
		changed, err := s.repo.MarkStatus(ctx, req.ID, RequestStatusPending, RequestStatusCancelled)
		if err != nil {
			return err
		}
		if !changed {
			return apperror.Conflict("only a pending request can be cancelled")
		}
		return s.repo.Release(ctx, req.RequestLines)
	})

	if err != nil {
		return Request{}, err
	}

	req.Status = RequestStatusCancelled
	s.cache.DropRequest(ctx, req.ID)
	s.publish(ctx, RoutingRequestCancelled, newRequestCancelled(req))

	return req, nil
}

func (s *Service) ProcessCancelled(
	ctx context.Context,
	e requestCancelled,
) {
	s.cache.DropRequest(ctx, e.RequestID)

	slog.InfoContext(ctx, "request cancelled",
		slog.String("example_request_id", e.RequestID),
		slog.Int("lines", len(e.Lines)))
}

func (s *Service) publish(
	ctx context.Context,
	routingKey string, body any,
) {
	if s.publisher == nil {
		s.noPublisher.Do(func() {
			slog.WarnContext(ctx, "rabbitmq is disabled, events are not published",
				slog.String("routing_key", routingKey))
		})
		return
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.publisher.Publish(ctx, routingKey, body); err != nil {
		slog.ErrorContext(ctx, "publishing an event failed",
			slog.String("routing_key", routingKey),
			slog.String("error", err.Error()))
	}
}

func (s *Service) fail(
	ctx context.Context,
	req Request,
) error {
	return s.tx.Run(ctx, func(ctx context.Context) error {
		changed, err := s.repo.MarkStatus(ctx, req.ID, RequestStatusPending, RequestStatusFailed)
		if err != nil || !changed {
			return err
		}

		return s.repo.Release(ctx, req.RequestLines)
	})
}

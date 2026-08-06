package example

import (
	"context"
	"errors"
	"gin-boilerplate/internal/apperror"
	"io"
	"log/slog"
	"mime/multipart"
)

const maxAvaBytes = 2 << 20

type Service struct {
	repo    repository
	cache   cacheStore
	storage objectStorage
	peers   peerCounter
}

type repository interface {
	Create(ctx context.Context, e *Example) error
	FindByID(ctx context.Context, id string) (Example, error)
	List(ctx context.Context, offset, limit int) ([]Example, int64, error)
	Update(ctx context.Context, id, username string) (Example, error)
	SetAvaKey(ctx context.Context, id, key string) error
	Delete(ctx context.Context, id string) (Example, error)
}
type cacheStore interface {
	Get(ctx context.Context, id string) (Example, bool)
	Set(ctx context.Context, e Example)
	Delete(ctx context.Context, id string)
}
type objectStorage interface {
	PutAva(ctx context.Context, id string, r io.Reader, size int64, contentType string) (string, error)
	RemoveAva(ctx context.Context, key string) error
}
type peerCounter interface {
	CounterPeers(ctx context.Context) (int64, error)
}

func NewService(
	repo repository,
	cache cacheStore,
	storage objectStorage,
	peers peerCounter,
) *Service {
	return &Service{
		repo:    repo,
		cache:   cache,
		storage: storage,
		peers:   peers,
	}
}

func mapError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return apperror.NotFound("example not found")
	case errors.Is(err, ErrUsernameTaken):
		return apperror.Conflict("username already taken")
	default:
		return apperror.From(err)
	}
}

func (s *Service) Create(
	ctx context.Context,
	req CreateRequest,
) (Response, error) {
	e := Example{Username: req.Username}
	if err := s.repo.Create(ctx, &e); err != nil {
		return Response{}, mapError(err)
	}

	return toResponse(e), nil
}

func (s *Service) Get(
	ctx context.Context,
	id string,
) (Response, error) {
	total, err := s.peers.CounterPeers(ctx)
	if err != nil {
		return Response{}, mapError(err)
	}
	if cached, ok := s.cache.Get(ctx, id); ok {
		return withPeers(toResponse(cached), total), nil
	}

	e, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return Response{}, mapError(err)
	}
	s.cache.Set(ctx, e)

	return withPeers(toResponse(e), total), nil
}

func (s *Service) List(
	ctx context.Context,
	offset, limit int,
) ([]Response, int64, error) {
	examples, total, err := s.repo.List(ctx, offset, limit)
	if err != nil {
		return nil, 0, mapError(err)
	}
	return toResponses(examples), total, nil
}

func (s *Service) Update(
	ctx context.Context,
	id string,
	req UpdateRequest,
) (Response, error) {
	example, err := s.repo.Update(ctx, id, req.Username)
	if err != nil {
		return Response{}, mapError(err)
	}
	s.cache.Delete(ctx, id)

	return toResponse(example), nil
}

func (s *Service) Delete(
	ctx context.Context,
	id string,
) error {
	e, err := s.repo.Delete(ctx, id)
	if err != nil {
		return mapError(err)
	}
	s.cache.Delete(ctx, id)

	if e.AvaKey == "" {
		return nil
	}

	if err := s.storage.RemoveAva(ctx, e.AvaKey); err != nil {
		slog.WarnContext(ctx, "avatar cleanup failed",
			slog.String("key", e.AvaKey),
			slog.String("error", err.Error()),
		)
	}

	return nil
}

func (s *Service) SetAva(
	ctx context.Context,
	id string,
	fh *multipart.FileHeader,
) (Response, error) {
	if fh.Size > maxAvaBytes {
		return Response{}, apperror.Validation("avatar is larger than 2MiB")
	}

	if _, err := s.repo.FindByID(ctx, id); err != nil {
		return Response{}, mapError(err)
	}

	f, err := fh.Open()
	if err != nil {
		return Response{}, apperror.Internal(err)
	}
	defer f.Close()

	key, err := s.storage.PutAva(ctx, id, f, fh.Size, fh.Header.Get("Content-Type"))
	if err != nil {
		return Response{}, apperror.Internal(err)
	}
	if err := s.repo.SetAvaKey(ctx, id, key); err != nil {
		return Response{}, mapError(err)
	}
	s.cache.Delete(ctx, id)

	return s.Get(ctx, id)
}

package example

import (
	"context"
	"errors"
	"gin-boilerplate/internal/apperror"
	"mime/multipart"
)

const maxAvaBytes = 2 << 20

type Service struct {
	repo    *Repository
	cache   *Cache
	storage *Storage
}

func NewService(repo *Repository, cache *Cache, storage *Storage) *Service {
	return &Service{
		repo:    repo,
		cache:   cache,
		storage: storage,
	}
}

func mapError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return apperror.NotFound("example not found")
	case errors.Is(err, ErrUsernameTaken):
		return apperror.Conflict("username already taken")
	default:
		return apperror.Internal(err)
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
	if cache, ok := s.cache.Get(ctx, id); ok {
		return toResponse(cache), nil
	}

	e, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return Response{}, mapError(err)
	}
	s.cache.Set(ctx, e)

	return toResponse(e), nil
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
	if err := s.repo.Delete(ctx, id); err != nil {
		return mapError(err)
	}
	s.cache.Delete(ctx, id)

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

	key, err := s.storage.PutAvatar(ctx, id, f, fh.Size, fh.Header.Get("Content-Type"))
	if err != nil {
		return Response{}, apperror.Internal(err)
	}
	if err := s.repo.SetAvatarKey(ctx, id, key); err != nil {
		return Response{}, mapError(err)
	}
	s.cache.Delete(ctx, id)

	return s.Get(ctx, id)
}

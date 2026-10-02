package example

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/minio/minio-go/v7"
)

var errStorageDisable = errors.New("receipt storage is disabled")

type Storage struct {
	client *minio.Client
	bucket string
}

func NewStorage(
	client *minio.Client,
	bucket string,
) *Storage {
	return &Storage{
		client: client,
		bucket: bucket,
	}
}

func (s *Storage) Put(
	ctx context.Context,
	key string,
	body io.Reader,
	size int64,
	contentType string,
) error {
	if s.client == nil {
		return errStorageDisable
	}

	_, err := s.client.PutObject(ctx, s.bucket, key, body, size, minio.PutObjectOptions{
		ContentType: contentType,
	})

	return err
}

func (s *Storage) URL(
	ctx context.Context,
	key string,
	ttl time.Duration,
) (string, error) {
	if s.client == nil {
		return "", errStorageDisable
	}

	u, err := s.client.PresignedGetObject(ctx, s.bucket, key, ttl, nil)
	if err != nil {
		return "", err
	}

	return u.String(), nil
}

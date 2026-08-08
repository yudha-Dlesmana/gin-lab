package example

import (
	"context"
	"io"
	"path"

	"github.com/minio/minio-go/v7"
)

type Storage struct {
	client *minio.Client
	bucket string
}

func NewStorage(client *minio.Client, bucket string) *Storage {
	return &Storage{
		client: client,
		bucket: bucket,
	}
}

func (s *Storage) PutAva(
	ctx context.Context,
	id string,
	r io.Reader,
	size int64,
	contentType string,
) (string, error) {
	key := path.Join("avatar", id)

	_, err := s.client.PutObject(
		ctx,
		s.bucket, key,
		r, size,
		minio.PutObjectOptions{
			ContentType: contentType,
		},
	)
	if err != nil {
		return "", err
	}

	return key, nil
}
func (s *Storage) RemoveAva(
	ctx context.Context,
	key string,
) error {
	return s.client.RemoveObject(
		ctx,
		s.bucket, key,
		minio.RemoveObjectOptions{},
	)
}

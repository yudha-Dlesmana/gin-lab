package storage

import (
	"context"
	"fmt"

	"github.com/minio/minio-go/v7"
)

type HealthStorage struct {
	client *minio.Client
	bucket string
}

func NewHealthStorage(client *minio.Client, bucket string) *HealthStorage {
	return &HealthStorage{client: client, bucket: bucket}
}

func (s *HealthStorage) Name() string {
	return "minio"
}

func (s *HealthStorage) Ping(ctx context.Context) error {
	exists, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("bucket not found: %s", s.bucket)
	}
	return nil
}

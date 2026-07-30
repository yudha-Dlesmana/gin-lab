package health

import (
	"context"
	"fmt"

	"github.com/minio/minio-go/v7"
)

type MinioChecker struct {
	client *minio.Client
	bucket string
}

func NewMinioChecker(client *minio.Client, bucket string) *MinioChecker {
	return &MinioChecker{client: client, bucket: bucket}
}

func (s *MinioChecker) Name() string {
	return "minio"
}

func (s *MinioChecker) Ping(ctx context.Context) error {
	exists, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("bucket not found: %s", s.bucket)
	}
	return nil
}

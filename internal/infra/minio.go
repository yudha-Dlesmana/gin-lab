package infra

import (
	"context"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"gin-boilerplate/internal/config"
)

func NewMinio(ctx context.Context, c config.MinioConfig) (*minio.Client, error) {
	base, err := minio.DefaultTransport(c.Secure())
	if err != nil {
		return nil, err
	}
	client, err := minio.New(c.Endpoint, &minio.Options{
		Creds:     credentials.NewStaticV4(c.AccessKey, c.SecretKey.Reveal(), ""),
		Secure:    c.Secure(),
		Transport: otelhttp.NewTransport(base),
	})
	if err != nil {
		return nil, err
	}
	exists, err := client.BucketExists(ctx, c.Bucket)
	if err != nil {
		return nil, err
	}
	if !exists {
		if err := client.MakeBucket(
			ctx,
			c.Bucket,
			minio.MakeBucketOptions{},
		); !bucketAlreadyThere(err) && err != nil {
			return nil, err
		}
	}
	return client, nil
}

func bucketAlreadyThere(err error) bool {
	switch minio.ToErrorResponse(err).Code {
	case minio.BucketAlreadyOwnedByYou, minio.BucketAlreadyExists:
		return true
	default:
		return false
	}
}

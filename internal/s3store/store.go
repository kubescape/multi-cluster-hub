package s3store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// maxPageSize is the most keys S3 lists, and deletes, in one request.
const maxPageSize = 1000

// Store is a hub.BlobStore on one bucket. The bucket must exist.
type Store struct {
	client   *s3.Client
	bucket   string
	pageSize int32
}

var _ hub.BlobStore = (*Store)(nil)

func New(client *s3.Client, bucket string) *Store {
	return &Store{client: client, bucket: bucket, pageSize: maxPageSize}
}

func (s *Store) Put(ctx context.Context, key hub.ObjectKey, object []byte) error {
	name, err := objectKey(key)
	if err != nil {
		return err
	}
	_, err = s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      &s.bucket,
		Key:         &name,
		Body:        bytes.NewReader(object),
		ContentType: aws.String("application/json"),
	})
	if err != nil {
		return fmt.Errorf("put %s: %w", name, err)
	}
	return nil
}

func (s *Store) Get(ctx context.Context, key hub.ObjectKey) ([]byte, error) {
	name, err := objectKey(key)
	if err != nil {
		return nil, err
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &name})
	if err != nil {
		var missing *types.NoSuchKey
		if errors.As(err, &missing) {
			return nil, hub.ErrNotFound
		}
		return nil, fmt.Errorf("get %s: %w", name, err)
	}
	defer out.Body.Close()
	object, err := io.ReadAll(out.Body)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return object, nil
}

func (s *Store) Delete(ctx context.Context, key hub.ObjectKey) error {
	name, err := objectKey(key)
	if err != nil {
		return err
	}
	// S3 does not report a missing key as an error.
	if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: &name}); err != nil {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	return nil
}

func (s *Store) List(ctx context.Context, cluster hub.ClusterID) ([]hub.ObjectKey, error) {
	var keys []hub.ObjectKey
	err := s.eachPage(ctx, cluster, func(names []string) error {
		for _, name := range names {
			key, err := parseObjectKey(name)
			if err != nil {
				return err
			}
			keys = append(keys, key)
		}
		return nil
	})
	return keys, err
}

func (s *Store) Purge(ctx context.Context, cluster hub.ClusterID) error {
	return s.eachPage(ctx, cluster, func(names []string) error {
		objects := make([]types.ObjectIdentifier, len(names))
		for i := range names {
			objects[i] = types.ObjectIdentifier{Key: &names[i]}
		}
		out, err := s.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: &s.bucket,
			Delete: &types.Delete{Objects: objects, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return fmt.Errorf("purge %s: %w", cluster, err)
		}
		if len(out.Errors) > 0 {
			first := out.Errors[0]
			return fmt.Errorf("purge %s: %d objects not deleted, first %s: %s",
				cluster, len(out.Errors), aws.ToString(first.Key), aws.ToString(first.Message))
		}
		return nil
	})
}

// eachPage calls visit with the names of a cluster's objects, one page at a time.
func (s *Store) eachPage(ctx context.Context, cluster hub.ClusterID, visit func(names []string) error) error {
	prefix, err := clusterPrefix(cluster)
	if err != nil {
		return err
	}
	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket:  &s.bucket,
		Prefix:  &prefix,
		MaxKeys: &s.pageSize,
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list %s: %w", prefix, err)
		}
		if len(page.Contents) == 0 {
			continue
		}
		names := make([]string, len(page.Contents))
		for i, object := range page.Contents {
			names[i] = aws.ToString(object.Key)
		}
		if err := visit(names); err != nil {
			return err
		}
	}
	return nil
}

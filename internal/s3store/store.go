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

// Store is a hub.BlobStore on one bucket.
type Store struct {
	client   *s3.Client
	bucket   string
	pageSize int32
}

var _ hub.BlobStore = (*Store)(nil)

type Options struct {
	// Endpoint is the address of an S3-compatible store. Empty means AWS S3.
	Endpoint string
	Region   string
	Bucket   string
	// Without an access key the requests are not signed.
	AccessKey string
	SecretKey string
}

// Open returns the store on a bucket, which must exist: the hub does not create it.
func Open(ctx context.Context, opts Options) (*Store, error) {
	options := s3.Options{
		Region:      opts.Region,
		Credentials: aws.AnonymousCredentials{},
		// Some S3-compatible stores reject the checksums that the SDK adds by default.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}
	if opts.AccessKey != "" {
		options.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: opts.AccessKey, SecretAccessKey: opts.SecretKey}, nil
		})
	}
	if opts.Endpoint != "" {
		options.BaseEndpoint = &opts.Endpoint
		// A store behind one address has no host name per bucket.
		options.UsePathStyle = true
	}
	client := s3.New(options)
	if _, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &opts.Bucket}); err != nil {
		var missing *types.NotFound
		if errors.As(err, &missing) {
			return nil, fmt.Errorf("bucket %q does not exist; create it before the hub starts", opts.Bucket)
		}
		return nil, fmt.Errorf("bucket %q: %w", opts.Bucket, err)
	}
	return &Store{client: client, bucket: opts.Bucket, pageSize: maxPageSize}, nil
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

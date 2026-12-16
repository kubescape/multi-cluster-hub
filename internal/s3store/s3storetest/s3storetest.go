// Package s3storetest gives tests a bucket of their own in a real S3-compatible store.
package s3storetest

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
)

// EndpointEnv overrides the address of store.json on a developer's machine.
const EndpointEnv = "HUB_TEST_S3_ENDPOINT"

//go:embed store.json
var settingsFile []byte

type Bucket struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
	Name      string `json:"-"`
}

// NewBucket creates a bucket in the store of store.json. The end of the test removes it with its objects.
func NewBucket(t *testing.T) Bucket {
	t.Helper()
	var bucket Bucket
	if err := json.Unmarshal(settingsFile, &bucket); err != nil {
		t.Fatalf("store.json: %v", err)
	}
	if endpoint := os.Getenv(EndpointEnv); endpoint != "" {
		bucket.Endpoint = endpoint
	}
	bucket.Name = "hub-test-" + uuid.NewString()

	client := s3.New(s3.Options{
		BaseEndpoint: &bucket.Endpoint,
		Region:       bucket.Region,
		UsePathStyle: true,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: bucket.AccessKey, SecretAccessKey: bucket.SecretKey}, nil
		}),
	})
	if _, err := client.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: &bucket.Name}); err != nil {
		t.Fatalf("These tests need an S3-compatible store at %s; TESTING.md shows how to start one. Create bucket: %v", bucket.Endpoint, err)
	}
	t.Cleanup(func() { remove(t, client, bucket.Name) })
	return bucket
}

func remove(t *testing.T, client *s3.Client, bucket string) {
	t.Helper()
	// The test's own context is already cancelled during cleanup.
	ctx := context.Background()
	pages := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{Bucket: &bucket})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			t.Errorf("list bucket %s: %v", bucket, err)
			return
		}
		for _, object := range page.Contents {
			if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &bucket, Key: object.Key}); err != nil {
				t.Errorf("delete %s: %v", aws.ToString(object.Key), err)
			}
		}
	}
	if _, err := client.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &bucket}); err != nil {
		t.Errorf("delete bucket %s: %v", bucket, err)
	}
}

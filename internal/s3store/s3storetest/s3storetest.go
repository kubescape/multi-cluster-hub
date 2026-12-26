// Package s3storetest gives tests a bucket of their own in a real S3-compatible store.
package s3storetest

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"sync"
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

	client := bucket.client()
	if _, err := client.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: &bucket.Name}); err != nil {
		t.Fatalf("These tests need an S3-compatible store at %s; TESTING.md shows how to start one. Create bucket: %v", bucket.Endpoint, err)
	}
	t.Cleanup(func() { remove(t, client, bucket.Name) })
	return bucket
}

func (b Bucket) client() *s3.Client {
	return s3.New(s3.Options{
		BaseEndpoint: &b.Endpoint,
		Region:       b.Region,
		UsePathStyle: true,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: b.AccessKey, SecretAccessKey: b.SecretKey}, nil
		}),
	})
}

// Outage removes the bucket and keeps its objects aside. The returned function, or the end of
// the test, brings the bucket back with them, as a store does after an outage.
func (b Bucket) Outage(t *testing.T) (end func()) {
	t.Helper()
	client := b.client()
	aside := b.Name + "-aside"
	if _, err := client.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: &aside}); err != nil {
		t.Fatalf("create bucket %s: %v", aside, err)
	}
	move(t, client, b.Name, aside)
	if _, err := client.DeleteBucket(context.Background(), &s3.DeleteBucketInput{Bucket: &b.Name}); err != nil {
		t.Fatalf("delete bucket %s: %v", b.Name, err)
	}
	var once sync.Once
	end = func() {
		once.Do(func() {
			if _, err := client.CreateBucket(context.Background(), &s3.CreateBucketInput{Bucket: &b.Name}); err != nil {
				t.Errorf("create bucket %s again: %v", b.Name, err)
				return
			}
			move(t, client, aside, b.Name)
			remove(t, client, aside)
		})
	}
	t.Cleanup(end)
	return end
}

// move copies every object of one bucket to another and removes it from the first.
func move(t *testing.T, client *s3.Client, from, to string) {
	t.Helper()
	ctx := context.Background()
	pages := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{Bucket: &from})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			t.Errorf("list bucket %s: %v", from, err)
			return
		}
		for _, object := range page.Contents {
			source := from + "/" + aws.ToString(object.Key)
			if _, err := client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: &to, Key: object.Key, CopySource: &source}); err != nil {
				t.Errorf("copy %s to %s: %v", source, to, err)
				continue
			}
			if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &from, Key: object.Key}); err != nil {
				t.Errorf("delete %s: %v", source, err)
			}
		}
	}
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

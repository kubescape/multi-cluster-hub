package s3store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
)

// The tests run against the S3-compatible store of settingsFile. endpointEnv overrides its address on a developer's machine.
const (
	settingsFile = "testdata/store.json"
	endpointEnv  = "HUB_TEST_S3_ENDPOINT"
)

func TestStore(t *testing.T) {
	hubtest.BlobStore(t, func(t *testing.T) hub.BlobStore { return newStore(t) })
}

func TestListAndPurgeGoPastOnePage(t *testing.T) {
	store, ctx := newStore(t), t.Context()
	store.pageSize = 2
	var want []string
	for i := range 5 {
		key := hub.ObjectKey{Cluster: "a", Kind: pods, Namespace: "default", Name: fmt.Sprintf("web-%d", i)}
		if err := store.Put(ctx, key, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		want = append(want, key.Name)
	}
	other := hub.ObjectKey{Cluster: "b", Kind: pods, Namespace: "default", Name: "web-0"}
	if err := store.Put(ctx, other, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}

	keys, err := store.List(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, key := range keys {
		got = append(got, key.Name)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("List(a) names = %v, want %v", got, want)
	}

	if err := store.Purge(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if keys, err := store.List(ctx, "a"); err != nil || len(keys) != 0 {
		t.Errorf("List(a) after purge = %v, %v, want empty", keys, err)
	}
	if _, err := store.Get(ctx, other); err != nil {
		t.Errorf("Get(b) after purging a: %v", err)
	}
}

func TestForeignKeyFailsListAndIsPurged(t *testing.T) {
	store, ctx := newStore(t), t.Context()
	_, err := store.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &store.bucket,
		Key:    aws.String("a/stray"),
		Body:   strings.NewReader("x"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if keys, err := store.List(ctx, "a"); err == nil {
		t.Errorf("List(a) = %v, want an error for the key a/stray", keys)
	}
	if err := store.Purge(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if keys, err := store.List(ctx, "a"); err != nil || len(keys) != 0 {
		t.Errorf("List(a) after purge = %v, %v, want empty", keys, err)
	}
}

// newStore returns a store on a new bucket, which is removed when the test ends.
func newStore(t *testing.T) *Store {
	t.Helper()
	endpoint := storeEndpoint(t)
	client := s3.New(s3.Options{
		BaseEndpoint: &endpoint,
		Region:       "us-east-1",
		UsePathStyle: true,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "hub-test", SecretAccessKey: "hub-test"}, nil
		}),
	})
	bucket := "hub-test-" + uuid.NewString()
	if _, err := client.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: &bucket}); err != nil {
		t.Fatalf("These tests need an S3-compatible store at %s; the README shows how to start one. Create bucket: %v", endpoint, err)
	}
	t.Cleanup(func() { removeBucket(t, client, bucket) })
	return New(client, bucket)
}

func storeEndpoint(t *testing.T) string {
	t.Helper()
	if endpoint := os.Getenv(endpointEnv); endpoint != "" {
		return endpoint
	}
	raw, err := os.ReadFile(settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	var settings struct{ Endpoint string }
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("%s: %v", settingsFile, err)
	}
	if settings.Endpoint == "" {
		t.Fatalf("%s has no endpoint", settingsFile)
	}
	return settings.Endpoint
}

func removeBucket(t *testing.T, client *s3.Client, bucket string) {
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

package s3store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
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
		if _, err := store.Put(ctx, key, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		want = append(want, key.Name)
	}
	other := hub.ObjectKey{Cluster: "b", Kind: pods, Namespace: "default", Name: "web-0"}
	otherID, err := store.Put(ctx, other, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}

	blobs, err := store.List(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, blob := range blobs {
		got = append(got, blob.Key.Name)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("List(a) names = %v, want %v", got, want)
	}

	if err := store.Purge(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if blobs, err := store.List(ctx, "a"); err != nil || len(blobs) != 0 {
		t.Errorf("List(a) after purge = %v, %v, want empty", blobs, err)
	}
	if _, err := store.Get(ctx, other, otherID); err != nil {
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

func TestOpen(t *testing.T) {
	bucket := s3storetest.NewBucket(t)
	ctx := t.Context()
	key := hub.ObjectKey{Cluster: "a", Kind: pods, Namespace: "default", Name: "web"}

	t.Run("without an access key", func(t *testing.T) {
		opts := options(bucket)
		opts.AccessKey, opts.SecretKey = "", ""
		store, err := Open(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		id, err := store.Put(ctx, key, []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := store.Get(ctx, key, id); err != nil || string(got) != `{}` {
			t.Errorf("Get() = %s, %v", got, err)
		}
	})

	t.Run("missing bucket", func(t *testing.T) {
		opts := options(bucket)
		opts.Bucket += "-missing"
		if _, err := Open(ctx, opts); err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Errorf("Open() error = %v, want one that says the bucket does not exist", err)
		}
	})

	t.Run("path style forced on", func(t *testing.T) {
		opts := options(bucket)
		opts.PathStyle = new(true)
		if _, err := Open(ctx, opts); err != nil {
			t.Errorf("Open() with path style: %v", err)
		}
	})
}

func TestCheckFailsWhileTheBucketIsGone(t *testing.T) {
	bucket := s3storetest.NewBucket(t)
	store, err := Open(t.Context(), options(bucket))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Check(t.Context()); err != nil {
		t.Fatalf("Check() = %v", err)
	}
	end := bucket.Outage(t)
	if err := store.Check(t.Context()); err == nil {
		t.Error("Check() succeeded without the bucket")
	}
	end()
	if err := store.Check(t.Context()); err != nil {
		t.Errorf("Check() after the bucket is back = %v", err)
	}
}

func TestPutRefusesAMalformedKey(t *testing.T) {
	key := hub.ObjectKey{Cluster: "a", Kind: pods, Namespace: "default", Name: "a/b"}
	if _, err := newStore(t).Put(t.Context(), key, []byte(`{}`)); !errors.Is(err, hub.ErrRefused) {
		t.Errorf("Put() = %v, want ErrRefused", err)
	}
}

func TestPathStyle(t *testing.T) {
	tests := []struct {
		name      string
		endpoint  string
		pathStyle *bool
		want      bool
	}{
		{name: "AWS S3", want: false},
		{name: "an endpoint", endpoint: "https://s3.example.com", want: true},
		{name: "an endpoint, forced off", endpoint: "https://s3.example.com", pathStyle: new(false), want: false},
		{name: "AWS S3, forced on", pathStyle: new(true), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := clientOptions(Options{Endpoint: tt.endpoint, Region: "us-east-1", PathStyle: tt.pathStyle}).UsePathStyle
			if got != tt.want {
				t.Errorf("UsePathStyle = %v, want %v", got, tt.want)
			}
		})
	}
}

func options(bucket s3storetest.Bucket) Options {
	return Options{
		Endpoint: bucket.Endpoint, Region: bucket.Region, Bucket: bucket.Name,
		AccessKey: bucket.AccessKey, SecretKey: bucket.SecretKey,
	}
}

// newStore returns a store on a new bucket, which is removed when the test ends.
func newStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.Context(), options(s3storetest.NewBucket(t)))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

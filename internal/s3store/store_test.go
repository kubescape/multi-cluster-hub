package s3store

import (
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
		if err := store.Put(ctx, key, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		if got, err := store.Get(ctx, key); err != nil || string(got) != `{}` {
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

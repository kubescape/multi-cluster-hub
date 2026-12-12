package ingest_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
)

var (
	pods = hub.Kind{Version: "v1", Resource: "pods"}
	web  = hub.ObjectKey{Cluster: "a", Kind: pods, Namespace: "default", Name: "web"}
)

func realStores(t *testing.T) (hub.BlobStore, hub.Index) {
	t.Helper()
	bucket := s3storetest.NewBucket(t)
	blobs, err := s3store.Open(t.Context(), s3store.Options{
		Endpoint: bucket.Endpoint, Region: bucket.Region, Bucket: bucket.Name,
		AccessKey: bucket.AccessKey, SecretKey: bucket.SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	index, err := sqlstore.NewIndex(db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	return blobs, index
}

func newIngester(t *testing.T, blobs hub.BlobStore, index hub.Index, extractors ...hub.Extractor) *ingest.Ingester {
	t.Helper()
	ingester, err := ingest.New(blobs, index, hubtest.Checksum, extractors)
	if err != nil {
		t.Fatal(err)
	}
	return ingester
}

func TestIngester(t *testing.T) {
	hubtest.Ingester(t, func(t *testing.T) hub.Ingester {
		blobs, index := realStores(t)
		return newIngester(t, blobs, index)
	})
}

// recorder notes the order of the store calls and fails the one named in failOn.
type recorder struct {
	calls  []string
	failOn string
	rows   []hub.Row
}

var errStore = errors.New("store failure")

func (r *recorder) call(name string) error {
	r.calls = append(r.calls, name)
	if name == r.failOn {
		return errStore
	}
	return nil
}

type recordingBlobs struct {
	hub.BlobStore
	*recorder
}

func (b recordingBlobs) Put(context.Context, hub.ObjectKey, []byte) error { return b.call("blob put") }
func (b recordingBlobs) Delete(context.Context, hub.ObjectKey) error      { return b.call("blob delete") }
func (b recordingBlobs) Purge(context.Context, hub.ClusterID) error       { return b.call("blob purge") }

type recordingIndex struct {
	hub.Index
	*recorder
}

func (x recordingIndex) Upsert(_ context.Context, _ hub.ObjectMeta, rows []hub.Row) error {
	x.rows = rows
	return x.call("index upsert")
}
func (x recordingIndex) Delete(context.Context, hub.ObjectKey) error { return x.call("index delete") }
func (x recordingIndex) Purge(context.Context, hub.ClusterID) error  { return x.call("index purge") }

func TestWriteOrder(t *testing.T) {
	ctx := t.Context()
	operations := map[string]func(*ingest.Ingester) error{
		"put":    func(g *ingest.Ingester) error { return g.Put(ctx, web, []byte(`{}`)) },
		"delete": func(g *ingest.Ingester) error { return g.Delete(ctx, web) },
		"purge":  func(g *ingest.Ingester) error { return g.Purge(ctx, "a") },
	}
	tests := []struct {
		operation string
		failOn    string
		want      []string
	}{
		{operation: "put", want: []string{"blob put", "index upsert"}},
		{operation: "put", failOn: "blob put", want: []string{"blob put"}},
		{operation: "put", failOn: "index upsert", want: []string{"blob put", "index upsert"}},
		{operation: "delete", want: []string{"index delete", "blob delete"}},
		{operation: "delete", failOn: "index delete", want: []string{"index delete"}},
		{operation: "delete", failOn: "blob delete", want: []string{"index delete", "blob delete"}},
		{operation: "purge", want: []string{"index purge", "blob purge"}},
		{operation: "purge", failOn: "index purge", want: []string{"index purge"}},
		{operation: "purge", failOn: "blob purge", want: []string{"index purge", "blob purge"}},
	}
	for _, tt := range tests {
		name := tt.operation
		if tt.failOn != "" {
			name += ", " + tt.failOn + " fails"
		}
		t.Run(name, func(t *testing.T) {
			calls := &recorder{failOn: tt.failOn}
			ingester := newIngester(t, recordingBlobs{recorder: calls}, recordingIndex{recorder: calls})
			err := operations[tt.operation](ingester)
			if failed := errors.Is(err, errStore); failed != (tt.failOn != "") {
				t.Errorf("error = %v with a failure on %q", err, tt.failOn)
			}
			if !slices.Equal(calls.calls, tt.want) {
				t.Errorf("store calls = %v, want %v", calls.calls, tt.want)
			}
		})
	}
}

// labelExtractor derives one row from pods and fails on an object without a label.
type labelExtractor struct{}

func (labelExtractor) Kind() hub.Kind { return pods }

func (labelExtractor) Extract(_ hub.ObjectKey, object []byte) ([]hub.Row, error) {
	if string(object) == `{}` {
		return nil, errors.New("no label")
	}
	return []hub.Row{{Table: "t1", Values: map[string]any{"label": string(object)}}}, nil
}

func TestExtractors(t *testing.T) {
	ctx := t.Context()
	tests := []struct {
		name   string
		key    hub.ObjectKey
		object string
		want   []hub.Row
	}{
		{name: "kind with an extractor", key: web, object: `{"label":"x"}`, want: []hub.Row{{Table: "t1", Values: map[string]any{"label": `{"label":"x"}`}}}},
		{name: "kind without an extractor", key: hub.ObjectKey{Cluster: "a", Kind: hub.Kind{Version: "v1", Resource: "nodes"}, Name: "node-1"}, object: `{"label":"x"}`},
		{name: "object the extractor cannot read", key: web, object: `{}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := &recorder{}
			ingester := newIngester(t, recordingBlobs{recorder: calls}, recordingIndex{recorder: calls}, labelExtractor{})
			if err := ingester.Put(ctx, tt.key, []byte(tt.object)); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(calls.rows, tt.want) {
				t.Errorf("rows = %v, want %v", calls.rows, tt.want)
			}
			if want := []string{"blob put", "index upsert"}; !slices.Equal(calls.calls, want) {
				t.Errorf("store calls = %v, want %v", calls.calls, want)
			}
		})
	}

	if _, err := ingest.New(nil, nil, hubtest.Checksum, []hub.Extractor{labelExtractor{}, labelExtractor{}}); err == nil {
		t.Error("New() with two extractors of one kind: error = nil")
	}
}

func TestGetIgnoresABlobThatIsNotIndexed(t *testing.T) {
	blobs, index := realStores(t)
	ingester, ctx := newIngester(t, blobs, index), t.Context()
	if err := blobs.Put(ctx, web, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := ingester.Get(ctx, web); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
}

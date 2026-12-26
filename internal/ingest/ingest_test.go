package ingest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
	"github.com/kubescape/multi-cluster-hub/internal/s3store"
	"github.com/kubescape/multi-cluster-hub/internal/s3store/s3storetest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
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
	index, err := sqlstore.NewIndex(sqlstoretest.Migrated(t, sqlstoretest.SQLite), sqlstore.RowTables)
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
// Its index holds every object under the blob "old", or nothing when it is empty.
type recorder struct {
	calls  []string
	failOn string
	empty  bool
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

func (b recordingBlobs) Put(context.Context, hub.ObjectKey, []byte) (string, error) {
	return "new", b.call("blob put")
}

func (b recordingBlobs) Delete(_ context.Context, _ hub.ObjectKey, blobID string) error {
	return b.call("blob delete " + blobID)
}

func (b recordingBlobs) Purge(context.Context, hub.ClusterID) error { return b.call("blob purge") }

type recordingIndex struct {
	hub.Index
	*recorder
}

func (x recordingIndex) Get(_ context.Context, key hub.ObjectKey) (hub.ObjectMeta, error) {
	if err := x.call("index get"); err != nil {
		return hub.ObjectMeta{}, err
	}
	if x.empty {
		return hub.ObjectMeta{}, hub.ErrNotFound
	}
	return hub.ObjectMeta{Key: key, BlobID: "old"}, nil
}

func (x recordingIndex) Upsert(_ context.Context, _ hub.ObjectMeta, rows []hub.Row) error {
	x.rows = rows
	return x.call("index upsert")
}
func (x recordingIndex) Delete(context.Context, hub.ObjectKey) error { return x.call("index delete") }
func (x recordingIndex) Purge(context.Context, hub.ClusterID) error  { return x.call("index purge") }

// The index entry is written after its blob, and a blob is removed only once
// no entry names it. A blob that cannot be removed does not fail the operation.
func TestWriteOrder(t *testing.T) {
	ctx := t.Context()
	operations := map[string]func(*ingest.Ingester) error{
		"put":    func(g *ingest.Ingester) error { return g.Put(ctx, web, []byte(`{}`)) },
		"delete": func(g *ingest.Ingester) error { return g.Delete(ctx, web) },
		"purge":  func(g *ingest.Ingester) error { return g.Purge(ctx, "a") },
	}
	tests := []struct {
		operation string
		empty     bool
		failOn    string
		tolerated bool
		want      []string
	}{
		{operation: "put", want: []string{"blob put", "index get", "index upsert", "blob delete old"}},
		{operation: "put", empty: true, want: []string{"blob put", "index get", "index upsert"}},
		{operation: "put", failOn: "blob put", want: []string{"blob put"}},
		{operation: "put", failOn: "index get", want: []string{"blob put", "index get", "blob delete new"}},
		{operation: "put", failOn: "index upsert", want: []string{"blob put", "index get", "index upsert", "blob delete new"}},
		{operation: "put", failOn: "blob delete old", tolerated: true, want: []string{"blob put", "index get", "index upsert", "blob delete old"}},
		{operation: "delete", want: []string{"index get", "index delete", "blob delete old"}},
		{operation: "delete", empty: true, want: []string{"index get"}},
		{operation: "delete", failOn: "index get", want: []string{"index get"}},
		{operation: "delete", failOn: "index delete", want: []string{"index get", "index delete"}},
		{operation: "delete", failOn: "blob delete old", tolerated: true, want: []string{"index get", "index delete", "blob delete old"}},
		{operation: "purge", want: []string{"index purge", "blob purge"}},
		{operation: "purge", failOn: "index purge", want: []string{"index purge"}},
		{operation: "purge", failOn: "blob purge", want: []string{"index purge", "blob purge"}},
	}
	for _, tt := range tests {
		name := tt.operation
		if tt.empty {
			name += " of an object the hub lacks"
		}
		if tt.failOn != "" {
			name += ", " + tt.failOn + " fails"
		}
		t.Run(name, func(t *testing.T) {
			calls := &recorder{failOn: tt.failOn, empty: tt.empty}
			ingester := newIngester(t, recordingBlobs{recorder: calls}, recordingIndex{recorder: calls})
			err := operations[tt.operation](ingester)
			if wantErr := tt.failOn != "" && !tt.tolerated; errors.Is(err, errStore) != wantErr || (err != nil && !wantErr) {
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
			calls := &recorder{empty: true}
			ingester := newIngester(t, recordingBlobs{recorder: calls}, recordingIndex{recorder: calls}, labelExtractor{})
			if err := ingester.Put(ctx, tt.key, []byte(tt.object)); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(calls.rows, tt.want) {
				t.Errorf("rows = %v, want %v", calls.rows, tt.want)
			}
			if want := []string{"blob put", "index get", "index upsert"}; !slices.Equal(calls.calls, want) {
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
	if _, err := blobs.Put(ctx, web, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := ingester.Get(ctx, web); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("Get() error = %v, want ErrNotFound", err)
	}
}

// replacedEntries stands for writes that happen between the two reads of a
// Get: every read of the index names the next blob of entries.
type replacedEntries struct {
	hub.Index
	entries []string
}

func (s *replacedEntries) Get(_ context.Context, key hub.ObjectKey) (hub.ObjectMeta, error) {
	blobID := s.entries[0]
	if len(s.entries) > 1 {
		s.entries = s.entries[1:]
	}
	return hub.ObjectMeta{Key: key, BlobID: blobID}, nil
}

// existingBlob holds only the blob "current".
type existingBlob struct{ hub.BlobStore }

func (existingBlob) Get(_ context.Context, _ hub.ObjectKey, blobID string) ([]byte, error) {
	if blobID != "current" {
		return nil, hub.ErrNotFound
	}
	return []byte(`{}`), nil
}

func TestGetFollowsAReplacedBlob(t *testing.T) {
	tests := []struct {
		name    string
		entries []string
		wantErr bool
	}{
		{name: "blob in place", entries: []string{"current"}},
		{name: "blob replaced once", entries: []string{"replaced", "current"}},
		{name: "blob replaced twice", entries: []string{"replaced", "replaced again", "current"}},
		{name: "blob missing", entries: []string{"missing"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ingester := newIngester(t, existingBlob{}, &replacedEntries{entries: tt.entries})
			got, err := ingester.Get(t.Context(), web)
			if tt.wantErr {
				if !errors.Is(err, hub.ErrNotFound) {
					t.Errorf("Get() error = %v, want ErrNotFound", err)
				}
			} else if err != nil || string(got) != `{}` {
				t.Errorf("Get() = %s, %v, want the current blob", got, err)
			}
		})
	}
}

func blobIDs(t *testing.T, blobs hub.BlobStore, cluster hub.ClusterID) []string {
	t.Helper()
	listed, err := blobs.List(t.Context(), cluster)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(listed))
	for i, blob := range listed {
		ids[i] = blob.ID
	}
	return ids
}

func TestWritesLeaveNoUnusedBlob(t *testing.T) {
	blobs, index := realStores(t)
	ingester, ctx := newIngester(t, blobs, index), t.Context()
	for _, value := range []string{"1", "2", "3"} {
		if err := ingester.Put(ctx, web, []byte(`{"data":{"k":"`+value+`"}}`)); err != nil {
			t.Fatal(err)
		}
	}
	stat, err := ingester.Stat(ctx, web)
	if err != nil {
		t.Fatal(err)
	}
	if got := blobIDs(t, blobs, web.Cluster); !slices.Equal(got, []string{stat.BlobID}) {
		t.Errorf("blobs after three writes = %v, want only %s, which the index names", got, stat.BlobID)
	}

	if err := ingester.Delete(ctx, web); err != nil {
		t.Fatal(err)
	}
	if got := blobIDs(t, blobs, web.Cluster); len(got) != 0 {
		t.Errorf("blobs after the delete = %v, want none", got)
	}
}

// The sweep removes the blobs that no index entry names, once they are old enough.
func TestSweep(t *testing.T) {
	blobs, index := realStores(t)
	ingester, ctx := newIngester(t, blobs, index), t.Context()
	gone := hub.ObjectKey{Cluster: "a", Kind: pods, Namespace: "default", Name: "gone"}
	elsewhere := hub.ObjectKey{Cluster: "b", Kind: pods, Namespace: "default", Name: "web"}
	if err := ingester.Put(ctx, web, []byte(`{"data":{"k":"v"}}`)); err != nil {
		t.Fatal(err)
	}
	named, err := ingester.Stat(ctx, web)
	if err != nil {
		t.Fatal(err)
	}
	// Leftovers: an older version of a stored object, a blob of an object that
	// is gone, and a blob of another cluster.
	for _, key := range []hub.ObjectKey{web, gone, elsewhere} {
		if _, err := blobs.Put(ctx, key, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}

	if removed, err := ingester.Sweep(ctx, "a", time.Hour); err != nil || removed != 0 {
		t.Errorf("Sweep() of young blobs = %d, %v, want 0", removed, err)
	}
	if got := blobIDs(t, blobs, "a"); len(got) != 3 {
		t.Fatalf("blobs of a after sweeping young blobs = %v, want all three", got)
	}

	// The store keeps whole seconds, so a blob of this second counts as old with no grace at all.
	if removed, err := ingester.Sweep(ctx, "a", 0); err != nil || removed != 2 {
		t.Errorf("Sweep() = %d, %v, want 2", removed, err)
	}
	if got := blobIDs(t, blobs, "a"); !slices.Equal(got, []string{named.BlobID}) {
		t.Errorf("blobs of a after the sweep = %v, want only %s, which the index names", got, named.BlobID)
	}
	if _, err := ingester.Get(ctx, web); err != nil {
		t.Errorf("Get() after the sweep: %v", err)
	}
	if got := blobIDs(t, blobs, "b"); len(got) != 1 {
		t.Errorf("blobs of b after sweeping a = %v, want its one blob", got)
	}
}

// Several writers and a reader work on one object at the same moment. Every
// read gives a whole object, and in the end the index entry and the blob it
// names are of the same write.
func TestWritersOfOneObjectStayConsistent(t *testing.T) {
	blobs, index := realStores(t)
	ingester, ctx := newIngester(t, blobs, index), t.Context()
	version := func(writer, round int) []byte {
		return fmt.Appendf(nil, `{"metadata":{"resourceVersion":"%d"},"data":{"writer":"%d"}}`, round, writer)
	}
	if err := ingester.Put(ctx, web, version(0, 0)); err != nil {
		t.Fatal(err)
	}

	const writers, rounds = 6, 5
	errs := make(chan error, writers+1)
	done := make(chan struct{})
	var writing, reading sync.WaitGroup
	for writer := range writers {
		writing.Go(func() {
			for round := range rounds {
				if err := ingester.Put(ctx, web, version(writer, round)); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	reading.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			object, err := ingester.Get(ctx, web)
			if err == nil && !json.Valid(object) {
				err = fmt.Errorf("not a whole object: %s", object)
			}
			if err != nil {
				errs <- fmt.Errorf("Get() during the writes: %w", err)
				return
			}
		}
	})
	writing.Wait()
	close(done)
	reading.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	stat, err := ingester.Stat(ctx, web)
	if err != nil {
		t.Fatal(err)
	}
	object, err := ingester.Get(ctx, web)
	if err != nil {
		t.Fatal(err)
	}
	if checksum, err := hubtest.Checksum(object); err != nil || checksum != stat.Checksum {
		t.Errorf("the object %s hashes to %s (%v), the index entry says %s", object, checksum, err, stat.Checksum)
	}
	if !slices.Contains(blobIDs(t, blobs, web.Cluster), stat.BlobID) {
		t.Errorf("the index names the blob %s, which the store does not hold", stat.BlobID)
	}
}

// A write that cannot succeed as it was given is refused. A failing store is not a refusal.
func TestRefusedWrites(t *testing.T) {
	bucket := s3storetest.NewBucket(t)
	blobs, err := s3store.Open(t.Context(), s3store.Options{
		Endpoint: bucket.Endpoint, Region: bucket.Region, Bucket: bucket.Name,
		AccessKey: bucket.AccessKey, SecretKey: bucket.SecretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	index, err := sqlstore.NewIndex(sqlstoretest.Migrated(t, sqlstoretest.SQLite), sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	ingester, ctx := newIngester(t, blobs, index), t.Context()
	if err := ingester.Put(ctx, web, []byte(`{"data":{"k":"v"}}`)); err != nil {
		t.Fatal(err)
	}
	slash := web
	slash.Name = "a/b"

	refused := map[string]error{
		"put of an object that is not JSON": ingester.Put(ctx, web, []byte(`not JSON`)),
		"put under a malformed key":         ingester.Put(ctx, slash, []byte(`{}`)),
		"patch that is not JSON":            ingester.Patch(ctx, web, "sum", []byte(`not JSON`)),
	}
	for name, err := range refused {
		if !errors.Is(err, hub.ErrRefused) {
			t.Errorf("%s: error = %v, want ErrRefused", name, err)
		}
	}
	if err := ingester.Patch(ctx, web, "another", []byte(`{"data":{"k":"w"}}`)); !errors.Is(err, hub.ErrChecksumMismatch) || errors.Is(err, hub.ErrRefused) {
		t.Errorf("patch with another checksum: error = %v, want ErrChecksumMismatch alone", err)
	}

	bucket.Outage(t)
	failing := map[string]error{
		"put":   ingester.Put(ctx, web, []byte(`{"data":{"k":"w"}}`)),
		"patch": ingester.Patch(ctx, web, "sum", []byte(`{"data":{"k":"w"}}`)),
	}
	for name, err := range failing {
		if err == nil || errors.Is(err, hub.ErrRefused) {
			t.Errorf("%s on a failing store: error = %v, want a failure that is not ErrRefused", name, err)
		}
	}
}

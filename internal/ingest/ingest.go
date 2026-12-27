// Package ingest holds the hub's rules for storing the objects of member clusters.
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	jsonpatch "github.com/evanphx/json-patch"
	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// Ingester keeps every version of an object as a blob of its own, and the
// object's metadata and rows in the index. The index entry names the blob that
// counts, so writing that entry is the one step that makes a new version
// visible, to this and to every other hub process.
type Ingester struct {
	blobs      hub.BlobStore
	index      hub.Index
	checksum   hub.ChecksumFunc
	extractors map[hub.Kind]hub.Extractor
}

var _ hub.Ingester = (*Ingester)(nil)

func New(blobs hub.BlobStore, index hub.Index, checksum hub.ChecksumFunc, extractors []hub.Extractor) (*Ingester, error) {
	byKind := map[hub.Kind]hub.Extractor{}
	for _, extractor := range extractors {
		if _, taken := byKind[extractor.Kind()]; taken {
			return nil, fmt.Errorf("two extractors for the kind %s", extractor.Kind())
		}
		byKind[extractor.Kind()] = extractor
	}
	return &Ingester{blobs: blobs, index: index, checksum: checksum, extractors: byKind}, nil
}

func (g *Ingester) Put(ctx context.Context, key hub.ObjectKey, object []byte) error {
	meta, err := g.describe(key, object)
	if err != nil {
		return err
	}
	return g.store(ctx, meta, object)
}

func (g *Ingester) Patch(ctx context.Context, key hub.ObjectKey, checksum string, patch []byte) error {
	// A patch against an empty object is the object itself. Applying it would drop its null fields.
	applied, err := jsonpatch.MergePatch([]byte(`{}`), patch)
	if err != nil {
		return fmt.Errorf("%w: apply patch: %w", hub.ErrRefused, err)
	}
	if alone, err := g.checksum(applied); err != nil {
		return fmt.Errorf("%w: hash object: %w", hub.ErrRefused, err)
	} else if alone == checksum {
		return g.Put(ctx, key, patch)
	}

	current, err := g.Get(ctx, key)
	if errors.Is(err, hub.ErrNotFound) {
		return hub.ErrChecksumMismatch
	}
	if err != nil {
		return err
	}
	patched, err := jsonpatch.MergePatch(current, patch)
	if err != nil {
		return fmt.Errorf("%w: apply patch: %w", hub.ErrRefused, err)
	}
	meta, err := g.describe(key, patched)
	if err != nil {
		return err
	}
	if meta.Checksum != checksum {
		return hub.ErrChecksumMismatch
	}
	return g.store(ctx, meta, patched)
}

func (g *Ingester) describe(key hub.ObjectKey, object []byte) (hub.ObjectMeta, error) {
	var parsed struct {
		Metadata struct {
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(object, &parsed); err != nil {
		return hub.ObjectMeta{}, fmt.Errorf("%w: parse object: %w", hub.ErrRefused, err)
	}
	checksum, err := g.checksum(object)
	if err != nil {
		return hub.ObjectMeta{}, fmt.Errorf("%w: hash object: %w", hub.ErrRefused, err)
	}
	return hub.ObjectMeta{Key: key, Checksum: checksum, ResourceVersion: parsed.Metadata.ResourceVersion, SyncedAt: time.Now()}, nil
}

// store keeps a Secret without its values. Its checksum stays that of the cluster's
// object, so the cluster does not send the object again.
func (g *Ingester) store(ctx context.Context, meta hub.ObjectMeta, object []byte) error {
	object, err := Redact(meta.Key.Kind, object)
	if err != nil {
		return fmt.Errorf("%w: redact the secret: %w", hub.ErrRefused, err)
	}
	blobID, err := g.blobs.Put(ctx, meta.Key, object)
	if err != nil {
		return err
	}
	meta.BlobID = blobID
	replaced, err := g.index.Get(ctx, meta.Key)
	if err != nil && !errors.Is(err, hub.ErrNotFound) {
		g.discard(ctx, meta.Key, blobID)
		return err
	}
	if err := g.index.Upsert(ctx, meta, g.rows(meta.Key, object)); err != nil {
		g.discard(ctx, meta.Key, blobID)
		return err
	}
	if replaced.BlobID != "" {
		g.discard(ctx, meta.Key, replaced.BlobID)
	}
	return nil
}

// discard removes a blob that no index entry names. A blob it cannot remove stays for the sweep.
func (g *Ingester) discard(ctx context.Context, key hub.ObjectKey, blobID string) {
	if err := g.blobs.Delete(ctx, key, blobID); err != nil {
		logger.L().Warning("cannot remove an unused blob",
			helpers.String("cluster", string(key.Cluster)), helpers.String("kind", key.Kind.String()),
			helpers.String("namespace", key.Namespace), helpers.String("name", key.Name), helpers.Error(err))
	}
}

// rows returns no rows for an object that its extractor cannot read: the object is still stored.
func (g *Ingester) rows(key hub.ObjectKey, object []byte) []hub.Row {
	extractor, ok := g.extractors[key.Kind]
	if !ok {
		return nil
	}
	rows, err := extractor.Extract(key, object)
	if err != nil {
		logger.L().Warning("cannot derive rows from an object, it is stored without them",
			helpers.String("cluster", string(key.Cluster)), helpers.String("kind", key.Kind.String()),
			helpers.String("namespace", key.Namespace), helpers.String("name", key.Name), helpers.Error(err))
		return nil
	}
	return rows
}

func (g *Ingester) Delete(ctx context.Context, key hub.ObjectKey) error {
	meta, err := g.index.Get(ctx, key)
	if errors.Is(err, hub.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := g.index.Delete(ctx, key); err != nil {
		return err
	}
	g.discard(ctx, key, meta.BlobID)
	return nil
}

func (g *Ingester) Get(ctx context.Context, key hub.ObjectKey) ([]byte, error) {
	var missing string
	for {
		meta, err := g.index.Get(ctx, key)
		if err != nil {
			return nil, err
		}
		object, err := g.blobs.Get(ctx, key, meta.BlobID)
		if !errors.Is(err, hub.ErrNotFound) {
			return object, err
		}
		// A write in between replaced the blob, unless the entry still names it.
		if meta.BlobID == missing {
			return nil, fmt.Errorf("the blob of an indexed object is missing: %w", err)
		}
		missing = meta.BlobID
	}
}

func (g *Ingester) Stat(ctx context.Context, key hub.ObjectKey) (hub.ObjectMeta, error) {
	return g.index.Get(ctx, key)
}

func (g *Ingester) List(ctx context.Context, cluster hub.ClusterID, kind hub.Kind) ([]hub.ObjectMeta, error) {
	return g.index.List(ctx, cluster, kind)
}

func (g *Ingester) Counts(ctx context.Context, cluster hub.ClusterID) (map[hub.Kind]int, error) {
	return g.index.Counts(ctx, cluster)
}

func (g *Ingester) NewestSync(ctx context.Context, cluster hub.ClusterID) (time.Time, error) {
	return g.index.NewestSync(ctx, cluster)
}

func (g *Ingester) Purge(ctx context.Context, cluster hub.ClusterID) error {
	if err := g.index.Purge(ctx, cluster); err != nil {
		return err
	}
	return g.blobs.Purge(ctx, cluster)
}

// Sweep removes the blobs of a cluster that no index entry names: leftovers of
// a crash or of two writes at the same moment. It spares the blobs stored less
// than grace ago, which may belong to a write that is not finished.
func (g *Ingester) Sweep(ctx context.Context, cluster hub.ClusterID, grace time.Duration) (removed int, err error) {
	blobs, err := g.blobs.List(ctx, cluster)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-grace)
	blobs = slices.DeleteFunc(blobs, func(blob hub.Blob) bool { return blob.StoredAt.After(cutoff) })
	if len(blobs) == 0 {
		return 0, nil
	}

	// An entry written from now on names a blob that is younger than the cutoff.
	named := map[string]bool{}
	counts, err := g.index.Counts(ctx, cluster)
	if err != nil {
		return 0, err
	}
	for kind := range counts {
		metas, err := g.index.List(ctx, cluster, kind)
		if err != nil {
			return 0, err
		}
		for _, meta := range metas {
			named[meta.BlobID] = true
		}
	}
	for _, blob := range blobs {
		if named[blob.ID] {
			continue
		}
		if err := g.blobs.Delete(ctx, blob.Key, blob.ID); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

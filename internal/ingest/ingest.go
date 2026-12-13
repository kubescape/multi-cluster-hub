// Package ingest holds the hub's rules for storing the objects of member clusters.
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	jsonpatch "github.com/evanphx/json-patch"
	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// Ingester keeps every object as a blob and its metadata and rows in the index.
// An object is stored when it is in the index: writes put the blob first and
// deletes remove it last, so an indexed object always has its blob.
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
		return fmt.Errorf("apply patch: %w", err)
	}
	if alone, err := g.checksum(applied); err != nil {
		return fmt.Errorf("hash object: %w", err)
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
		return fmt.Errorf("apply patch: %w", err)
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
		return hub.ObjectMeta{}, fmt.Errorf("parse object: %w", err)
	}
	checksum, err := g.checksum(object)
	if err != nil {
		return hub.ObjectMeta{}, fmt.Errorf("hash object: %w", err)
	}
	return hub.ObjectMeta{Key: key, Checksum: checksum, ResourceVersion: parsed.Metadata.ResourceVersion, SyncedAt: time.Now()}, nil
}

func (g *Ingester) store(ctx context.Context, meta hub.ObjectMeta, object []byte) error {
	if err := g.blobs.Put(ctx, meta.Key, object); err != nil {
		return err
	}
	return g.index.Upsert(ctx, meta, g.rows(meta.Key, object))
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
	if err := g.index.Delete(ctx, key); err != nil {
		return err
	}
	return g.blobs.Delete(ctx, key)
}

func (g *Ingester) Get(ctx context.Context, key hub.ObjectKey) ([]byte, error) {
	// A blob without an index entry is a leftover of a failed write or delete.
	if _, err := g.index.Get(ctx, key); err != nil {
		return nil, err
	}
	object, err := g.blobs.Get(ctx, key)
	if errors.Is(err, hub.ErrNotFound) {
		return nil, fmt.Errorf("the blob of an indexed object is missing: %w", err)
	}
	return object, err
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

func (g *Ingester) Purge(ctx context.Context, cluster hub.ClusterID) error {
	if err := g.index.Purge(ctx, cluster); err != nil {
		return err
	}
	return g.blobs.Purge(ctx, cluster)
}

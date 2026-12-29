// Package hub defines the contracts between the hub's components.
// Changing an interface here needs maintainer approval.
package hub

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound         = errors.New("not found")
	ErrAlreadyExists    = errors.New("already exists")
	ErrChecksumMismatch = errors.New("checksum mismatch")
	ErrUnauthorized     = errors.New("unauthorized")
	ErrRefused          = errors.New("refused")
)

// ClusterID identifies a member cluster. Clusters send it as their account.
type ClusterID string

type Kind struct {
	Group    string // empty for the core group
	Version  string
	Resource string
}

func (k Kind) String() string {
	return k.Group + "/" + k.Version + "/" + k.Resource
}

type ObjectKey struct {
	Cluster   ClusterID
	Kind      Kind
	Namespace string // empty for cluster-scoped objects
	Name      string
}

type ObjectMeta struct {
	Key             ObjectKey
	Checksum        string
	ResourceVersion string
	SyncedAt        time.Time
	BlobID          string
}

// Row is one record of a table derived from an object. Values maps a column to a string,
// int64, float64, bool, or time.Time; a time comes back in UTC, cut to the microsecond.
// The index stores the object's key with every row, so no value can be named
// cluster_id, api_group, api_version, resource, namespace, or name.
type Row struct {
	Table  string
	Values map[string]any
	// Key is the object the row came from. Rows sets it; Upsert takes the key of the metadata.
	Key ObjectKey
}

type Cluster struct {
	ID   ClusterID
	Name string
	// Connected is true while a connection is recorded and the cluster was heard from
	// within the synchronizer's idle timeout: data or a ping, from any hub process.
	Connected bool
	LastSeen  time.Time // zero until the cluster first connects
	// PassInterval is the cluster's own time between reconciliations. Nil uses the hub's default.
	PassInterval *time.Duration
}

// Framework is a compliance framework: a named list of Kubescape control IDs.
type Framework struct {
	Name        string
	Description string
	ControlIDs  []string
	// Custom marks a framework made in the hub rather than bundled with it.
	Custom bool
}

// ChecksumFunc hashes an object the way member clusters do.
type ChecksumFunc func(object []byte) (string, error)

// Ingester is what the sync endpoint calls for the messages of a cluster.
type Ingester interface {
	// Put stores a JSON object, replacing any previous version.
	Put(ctx context.Context, key ObjectKey, object []byte) error
	// Patch applies a JSON merge patch to the stored object. A patch that hashes to checksum when
	// applied to an empty object is the whole object: it is stored as it is and replaces the stored
	// one. Patch returns ErrChecksumMismatch, storing nothing, when neither result hashes to checksum.
	Patch(ctx context.Context, key ObjectKey, checksum string, patch []byte) error
	// Delete removes the object. A missing object is not an error.
	Delete(ctx context.Context, key ObjectKey) error
	// Get returns the stored object, or ErrNotFound.
	Get(ctx context.Context, key ObjectKey) ([]byte, error)
	// Stat returns the stored object's metadata, or ErrNotFound.
	Stat(ctx context.Context, key ObjectKey) (ObjectMeta, error)
	// List returns the objects of one kind in a cluster, ordered by namespace, then name.
	List(ctx context.Context, cluster ClusterID, kind Kind) ([]ObjectMeta, error)
	// Counts returns the number of objects per kind in a cluster.
	Counts(ctx context.Context, cluster ClusterID) (map[Kind]int, error)
	// NewestSync returns the latest SyncedAt of a cluster's objects, or the zero time when it has none.
	NewestSync(ctx context.Context, cluster ClusterID) (time.Time, error)
	// Purge removes every object of a cluster.
	Purge(ctx context.Context, cluster ClusterID) error
}

// Blob is one stored version of an object.
type Blob struct {
	Key      ObjectKey
	ID       string
	StoredAt time.Time
}

// BlobStore holds the raw objects. Every Put makes a new blob, so the versions
// of an object never overwrite each other: the index says which one counts.
type BlobStore interface {
	// Put stores an object as a new blob and returns the blob's ID.
	Put(ctx context.Context, key ObjectKey, object []byte) (blobID string, err error)
	// Get returns a blob, or ErrNotFound.
	Get(ctx context.Context, key ObjectKey, blobID string) ([]byte, error)
	// Delete removes a blob. A missing blob is not an error.
	Delete(ctx context.Context, key ObjectKey, blobID string) error
	// List returns the blobs of a cluster in no particular order.
	List(ctx context.Context, cluster ClusterID) ([]Blob, error)
	// Purge removes every blob of a cluster.
	Purge(ctx context.Context, cluster ClusterID) error
}

// Index holds the metadata of every object and the rows derived from it.
type Index interface {
	// Upsert stores the metadata and replaces the rows derived from the object.
	Upsert(ctx context.Context, meta ObjectMeta, rows []Row) error
	// Delete removes the metadata and the derived rows. A missing object is not an error.
	Delete(ctx context.Context, key ObjectKey) error
	// Get returns the metadata, or ErrNotFound.
	Get(ctx context.Context, key ObjectKey) (ObjectMeta, error)
	// List returns the objects of one kind in a cluster, ordered by namespace, then name.
	List(ctx context.Context, cluster ClusterID, kind Kind) ([]ObjectMeta, error)
	// Counts returns the number of objects per kind in a cluster.
	Counts(ctx context.Context, cluster ClusterID) (map[Kind]int, error)
	// NewestSync returns the latest SyncedAt of a cluster's objects, or the zero time when it has none.
	NewestSync(ctx context.Context, cluster ClusterID) (time.Time, error)
	// Rows returns the derived rows of one table for a cluster, each with the key of its object,
	// in no particular order.
	Rows(ctx context.Context, cluster ClusterID, table string) ([]Row, error)
	// Query returns the derived rows that query selects, in no particular order.
	Query(ctx context.Context, query RowQuery) ([]Row, error)
	// Purge removes everything of a cluster.
	Purge(ctx context.Context, cluster ClusterID) error
}

// RowQuery selects the derived rows of one table.
type RowQuery struct {
	Table string
	// Clusters keeps the rows of these clusters. Empty keeps none, so that a forgotten list reads nothing.
	Clusters []ClusterID
	// Where keeps the rows that meet every condition.
	Where []Condition
	// Of keeps the rows whose object also has a row that Of selects. Its Clusters, GroupBy, Sum, and Count stay empty.
	Of *RowQuery
	// GroupBy, Sum, and Count make one row per cluster and distinct values of GroupBy. That row has
	// only Key.Cluster, the GroupBy values, the int64 totals of Sum, and its number of rows under Count.
	GroupBy []string
	Sum     []string
	Count   string
}

// Condition keeps the rows whose value of Column is one of Values, or with Not, none of them.
type Condition struct {
	Column string
	Values []any
	Not    bool
}

// Extractor derives the rows to index from the objects of one kind.
type Extractor interface {
	Kind() Kind
	// Extract must not keep or change object.
	Extract(key ObjectKey, object []byte) ([]Row, error)
}

// CredentialStore holds one access key per cluster.
type CredentialStore interface {
	// Issue returns a new access key and invalidates the previous one. The key cannot be read again.
	Issue(ctx context.Context, cluster ClusterID) (accessKey string, err error)
	// Verify returns ErrUnauthorized unless accessKey is the cluster's current key.
	Verify(ctx context.Context, cluster ClusterID, accessKey string) error
	// Revoke invalidates the cluster's key. A cluster without a key is not an error.
	Revoke(ctx context.Context, cluster ClusterID) error
}

// Registry holds the member clusters and their live connections.
type Registry interface {
	// Add registers a cluster under a new ID. It returns ErrAlreadyExists when the name is taken.
	Add(ctx context.Context, name string) (Cluster, error)
	// Get returns the cluster, or ErrNotFound.
	Get(ctx context.Context, id ClusterID) (Cluster, error)
	// List returns all clusters ordered by name.
	List(ctx context.Context) ([]Cluster, error)
	// Remove forgets the cluster, or returns ErrNotFound. It closes the cluster's connection at
	// once in this process; another hub process closes it at its next Touch.
	Remove(ctx context.Context, id ClusterID) error
	// Connect records a new connection, or returns ErrNotFound for an unknown cluster. It closes
	// the one it replaces at once in this process; another hub process closes it at its next Touch.
	Connect(ctx context.Context, id ClusterID, connectionID string, closeConnection func()) error
	// Disconnect records that a connection ended. It is ignored once a newer connection has replaced it.
	Disconnect(ctx context.Context, id ClusterID, connectionID string) error
	// Touch records that the cluster was heard from, or returns ErrNotFound. When another hub
	// process replaced or removed the connection this process holds, Touch closes it.
	Touch(ctx context.Context, id ClusterID) error
	// SetPassInterval sets the cluster's own interval, or clears it with nil. It returns ErrNotFound for an unknown cluster.
	SetPassInterval(ctx context.Context, id ClusterID, interval *time.Duration) error
}

// FrameworkStore holds the custom frameworks. A name is unique in any case, and every method matches it in any case.
// The store keeps a framework as it is given and returns it with Custom set.
type FrameworkStore interface {
	// Create stores a new framework, or returns ErrAlreadyExists when its name is taken.
	Create(ctx context.Context, framework Framework) error
	// Get returns the framework, or ErrNotFound.
	Get(ctx context.Context, name string) (Framework, error)
	// List returns every framework ordered by name, byte by byte.
	List(ctx context.Context) ([]Framework, error)
	// Replace changes the description and the control IDs of the framework of that name, or returns ErrNotFound.
	Replace(ctx context.Context, framework Framework) error
	// Delete removes the framework, or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
}

// Catalogue is a regolibrary catalogue that a hub process loaded at run time.
type Catalogue struct {
	Version string
	// URL is where the release's files were loaded from.
	URL      string
	LoadedAt time.Time
	// Generation grows with every replacement of the stored catalogue. The store sets it.
	Generation int64
	// Data is the catalogue in the format of the one bundled with the hub.
	Data []byte
}

// CatalogueStore holds the one catalogue that every hub process scores with.
type CatalogueStore interface {
	// Generation returns the generation of the stored catalogue, or 0 when there is none.
	Generation(ctx context.Context) (int64, error)
	// Get returns the stored catalogue, or ErrNotFound.
	Get(ctx context.Context) (Catalogue, error)
	// Put replaces the stored catalogue in one step, unless it already has the same URL and data, and reports
	// whether it replaced it. Two processes that put the same catalogue at once replace it once.
	Put(ctx context.Context, catalogue Catalogue) (replaced bool, err error)
}

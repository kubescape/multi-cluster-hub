package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

type connection struct {
	id    string
	close func()
}

// Registry keeps the member clusters in the clusters table. A cluster is connected
// while its row names a connection and the cluster was heard from within idle.
// Several hub processes may share the table: each keeps in memory only the close
// functions of the connections it holds.
type Registry struct {
	db   *DB
	idle time.Duration
	// mu keeps connection_id and connections in step.
	mu          sync.Mutex
	connections map[hub.ClusterID]connection
}

var _ hub.Registry = (*Registry)(nil)

// NewRegistry returns a registry where a cluster that was not heard from for idle shows as disconnected.
func NewRegistry(db *DB, idle time.Duration) *Registry {
	return &Registry{db: db, idle: idle, connections: map[hub.ClusterID]connection{}}
}

func (r *Registry) Add(ctx context.Context, name string) (hub.Cluster, error) {
	cluster := hub.Cluster{ID: hub.ClusterID(uuid.NewString()), Name: name}
	result, err := r.db.ExecContext(ctx,
		`INSERT INTO clusters (id, name, created_at) VALUES ($1, $2, $3) ON CONFLICT (name) DO NOTHING`,
		string(cluster.ID), name, time.Now().UnixMilli())
	if err != nil {
		return hub.Cluster{}, err
	}
	if inserted, err := result.RowsAffected(); err != nil {
		return hub.Cluster{}, err
	} else if inserted == 0 {
		return hub.Cluster{}, hub.ErrAlreadyExists
	}
	return cluster, nil
}

const selectClusters = `SELECT id, name, last_seen, connection_id, pass_interval FROM clusters`

func (r *Registry) scanCluster(row interface{ Scan(...any) error }) (hub.Cluster, error) {
	var (
		cluster      hub.Cluster
		lastSeen     sql.NullInt64
		connectionID sql.NullString
		passInterval sql.NullInt64
	)
	if err := row.Scan(&cluster.ID, &cluster.Name, &lastSeen, &connectionID, &passInterval); err != nil {
		return hub.Cluster{}, err
	}
	if lastSeen.Valid {
		cluster.LastSeen = time.UnixMilli(lastSeen.Int64)
	}
	if passInterval.Valid {
		interval := time.Duration(passInterval.Int64) * time.Millisecond
		cluster.PassInterval = &interval
	}
	cluster.Connected = connectionID.Valid && time.Since(cluster.LastSeen) < r.idle
	return cluster, nil
}

func (r *Registry) Get(ctx context.Context, id hub.ClusterID) (hub.Cluster, error) {
	cluster, err := r.scanCluster(r.db.QueryRowContext(ctx, selectClusters+` WHERE id = $1`, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return hub.Cluster{}, hub.ErrNotFound
	}
	return cluster, err
}

func (r *Registry) List(ctx context.Context) ([]hub.Cluster, error) {
	rows, err := r.db.QueryContext(ctx, selectClusters+` ORDER BY `+r.db.Dialect.ByteOrder("name"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var clusters []hub.Cluster
	for rows.Next() {
		cluster, err := r.scanCluster(rows)
		if err != nil {
			return nil, err
		}
		clusters = append(clusters, cluster)
	}
	return clusters, rows.Err()
}

// changed runs a statement that targets one cluster and reports whether it matched a row.
func (r *Registry) changed(ctx context.Context, query string, args ...any) (bool, error) {
	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// Remove closes the cluster's connection when this process holds it. Another
// process that holds it closes it at its next Touch.
func (r *Registry) Remove(ctx context.Context, id hub.ClusterID) error {
	r.mu.Lock()
	removed, err := r.changed(ctx, `DELETE FROM clusters WHERE id = $1`, string(id))
	current, connected := r.connections[id]
	if removed {
		delete(r.connections, id)
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if !removed {
		return hub.ErrNotFound
	}
	if connected {
		current.close()
	}
	return nil
}

// Connect closes the connection it replaces when this process holds it. Another
// process that holds it closes it at its next Touch.
func (r *Registry) Connect(ctx context.Context, id hub.ClusterID, connectionID string, closeConnection func()) error {
	r.mu.Lock()
	found, err := r.changed(ctx, `UPDATE clusters SET connection_id = $1, last_seen = $2 WHERE id = $3`,
		connectionID, time.Now().UnixMilli(), string(id))
	replaced, hadConnection := r.connections[id]
	if found {
		r.connections[id] = connection{id: connectionID, close: closeConnection}
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if !found {
		return hub.ErrNotFound
	}
	if hadConnection {
		replaced.close()
	}
	return nil
}

func (r *Registry) Disconnect(ctx context.Context, id hub.ClusterID, connectionID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, err := r.changed(ctx, `UPDATE clusters SET connection_id = NULL, last_seen = $1 WHERE id = $2 AND connection_id = $3`,
		time.Now().UnixMilli(), string(id), connectionID)
	if current {
		delete(r.connections, id)
	}
	return err
}

func (r *Registry) SetPassInterval(ctx context.Context, id hub.ClusterID, interval *time.Duration) error {
	var millis sql.NullInt64
	if interval != nil {
		millis = sql.NullInt64{Int64: interval.Milliseconds(), Valid: true}
	}
	return r.changeOne(ctx, `UPDATE clusters SET pass_interval = $1 WHERE id = $2`, millis, string(id))
}

// Touch records that the cluster was heard from. When this process holds the
// cluster's connection and another process replaced or removed it, Touch closes it.
func (r *Registry) Touch(ctx context.Context, id hub.ClusterID) error {
	now := time.Now().UnixMilli()
	r.mu.Lock()
	held, holds := r.connections[id]
	if !holds {
		r.mu.Unlock()
		return r.changeOne(ctx, `UPDATE clusters SET last_seen = $1 WHERE id = $2`, now, string(id))
	}
	current, err := r.changed(ctx, `UPDATE clusters SET last_seen = $1 WHERE id = $2 AND connection_id = $3`,
		now, string(id), held.id)
	if err == nil && !current {
		delete(r.connections, id)
	}
	r.mu.Unlock()
	if err != nil || current {
		return err
	}
	held.close()
	// The row belongs to the newer connection now; only its absence is news.
	_, err = r.Get(ctx, id)
	return err
}

// changeOne runs a statement that targets one cluster, or returns hub.ErrNotFound.
func (r *Registry) changeOne(ctx context.Context, query string, args ...any) error {
	found, err := r.changed(ctx, query, args...)
	if err != nil {
		return err
	}
	if !found {
		return hub.ErrNotFound
	}
	return nil
}

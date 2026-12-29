package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// CatalogueStore keeps the regolibrary catalogue loaded at run time in the catalogue table.
type CatalogueStore struct {
	db *DB
}

var _ hub.CatalogueStore = (*CatalogueStore)(nil)

func NewCatalogueStore(db *DB) *CatalogueStore {
	return &CatalogueStore{db: db}
}

func (s *CatalogueStore) Generation(ctx context.Context) (int64, error) {
	var generation int64
	err := s.db.QueryRowContext(ctx, `SELECT generation FROM catalogue WHERE id = 1`).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return generation, err
}

func (s *CatalogueStore) Get(ctx context.Context) (hub.Catalogue, error) {
	var c hub.Catalogue
	var loadedAt int64
	var data string
	err := s.db.QueryRowContext(ctx, `SELECT generation, version, url, loaded_at, data FROM catalogue WHERE id = 1`).
		Scan(&c.Generation, &c.Version, &c.URL, &loadedAt, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return hub.Catalogue{}, hub.ErrNotFound
	}
	if err != nil {
		return hub.Catalogue{}, err
	}
	c.LoadedAt = time.UnixMilli(loadedAt).UTC()
	c.Data = []byte(data)
	return c, nil
}

// Put is one statement, so that processes that load at once never leave a mix of two catalogues.
func (s *CatalogueStore) Put(ctx context.Context, c hub.Catalogue) (bool, error) {
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO catalogue (id, generation, version, url, loaded_at, data) VALUES (1, 1, $1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET generation = catalogue.generation + 1, version = excluded.version,
			url = excluded.url, loaded_at = excluded.loaded_at, data = excluded.data
		WHERE catalogue.url <> excluded.url OR catalogue.data <> excluded.data`,
		c.Version, c.URL, c.LoadedAt.UnixMilli(), string(c.Data))
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed > 0, err
}

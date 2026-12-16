package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// FrameworkStore keeps the custom frameworks in the frameworks table.
type FrameworkStore struct {
	db *DB
}

var _ hub.FrameworkStore = (*FrameworkStore)(nil)

func NewFrameworkStore(db *DB) *FrameworkStore {
	return &FrameworkStore{db: db}
}

func (s *FrameworkStore) Create(ctx context.Context, framework hub.Framework) error {
	controlIDs, err := json.Marshal(framework.ControlIDs)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO frameworks (name_key, name, description, control_ids, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (name_key) DO NOTHING`,
		strings.ToLower(framework.Name), framework.Name, framework.Description, string(controlIDs), now, now)
	return changedOne(result, err, hub.ErrAlreadyExists)
}

func (s *FrameworkStore) Get(ctx context.Context, name string) (hub.Framework, error) {
	framework, err := scanFramework(s.db.QueryRowContext(ctx,
		`SELECT name, description, control_ids FROM frameworks WHERE name_key = $1`, strings.ToLower(name)))
	if errors.Is(err, sql.ErrNoRows) {
		return hub.Framework{}, hub.ErrNotFound
	}
	return framework, err
}

func (s *FrameworkStore) List(ctx context.Context) ([]hub.Framework, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, description, control_ids FROM frameworks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var frameworks []hub.Framework
	for rows.Next() {
		framework, err := scanFramework(rows)
		if err != nil {
			return nil, err
		}
		frameworks = append(frameworks, framework)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Sorted here: the order of ORDER BY depends on the database's collation.
	slices.SortFunc(frameworks, func(a, b hub.Framework) int { return strings.Compare(a.Name, b.Name) })
	return frameworks, nil
}

func (s *FrameworkStore) Replace(ctx context.Context, framework hub.Framework) error {
	controlIDs, err := json.Marshal(framework.ControlIDs)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx,
		`UPDATE frameworks SET description = $1, control_ids = $2, updated_at = $3 WHERE name_key = $4`,
		framework.Description, string(controlIDs), time.Now().UnixMilli(), strings.ToLower(framework.Name))
	return changedOne(result, err, hub.ErrNotFound)
}

func (s *FrameworkStore) Delete(ctx context.Context, name string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM frameworks WHERE name_key = $1`, strings.ToLower(name))
	return changedOne(result, err, hub.ErrNotFound)
}

// changedOne returns otherwise when a statement changed no row.
func changedOne(result sql.Result, err error, otherwise error) error {
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return otherwise
	}
	return nil
}

func scanFramework(row interface{ Scan(...any) error }) (hub.Framework, error) {
	framework := hub.Framework{Custom: true}
	var controlIDs string
	if err := row.Scan(&framework.Name, &framework.Description, &controlIDs); err != nil {
		return hub.Framework{}, err
	}
	if err := json.Unmarshal([]byte(controlIDs), &framework.ControlIDs); err != nil {
		return hub.Framework{}, err
	}
	return framework, nil
}

package sqlstore

import (
	"context"
	"crypto/subtle"
	"database/sql"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const (
	hubTokenSetting = "hubTokenHash"
	// The row exists only while the token must be changed.
	hubTokenMustChangeSetting = "hubTokenMustChange"
)

// HubToken keeps a SHA-256 hash of the hub token in the settings table, so
// every hub process on the database knows the same token.
type HubToken struct {
	db *DB
}

func NewHubToken(db *DB) *HubToken {
	return &HubToken{db: db}
}

// read returns the hash of the token, "" when there is none, and whether the token must be changed.
func (h *HubToken) read(ctx context.Context) (hash string, mustChange bool, err error) {
	rows, err := h.db.QueryContext(ctx, `SELECT name, value FROM settings WHERE name IN ($1, $2)`,
		hubTokenSetting, hubTokenMustChangeSetting)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return "", false, err
		}
		if name == hubTokenSetting {
			hash = value
		} else {
			mustChange = true
		}
	}
	return hash, mustChange && hash != "", rows.Err()
}

// Status tells whether the hub has a token, and whether that token must be changed.
func (h *HubToken) Status(ctx context.Context) (set, mustChange bool, err error) {
	hash, mustChange, err := h.read(ctx)
	return hash != "", mustChange, err
}

// Verify returns hub.ErrUnauthorized unless token is the hub token, and tells
// whether the token must be changed. A hub without a token accepts none.
func (h *HubToken) Verify(ctx context.Context, token string) (mustChange bool, err error) {
	want, mustChange, err := h.read(ctx)
	if err != nil {
		return false, err
	}
	if want == "" || subtle.ConstantTimeCompare([]byte(want), []byte(hashAccessKey(token))) != 1 {
		return false, hub.ErrUnauthorized
	}
	return mustChange, nil
}

// SetFirst gives a hub without a token its token, or returns hub.ErrAlreadyExists.
func (h *HubToken) SetFirst(ctx context.Context, token string, mustChange bool) error {
	return h.inTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx,
			`INSERT INTO settings (name, value) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING`,
			hubTokenSetting, hashAccessKey(token))
		if err != nil {
			return err
		}
		if inserted, err := result.RowsAffected(); err != nil {
			return err
		} else if inserted == 0 {
			return hub.ErrAlreadyExists
		}
		return setMustChange(ctx, tx, mustChange)
	})
}

// Replace puts a new token in place of the current one, or returns hub.ErrNotFound when there is none.
func (h *HubToken) Replace(ctx context.Context, token string, mustChange bool) error {
	return h.inTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE settings SET value = $1 WHERE name = $2`, hashAccessKey(token), hubTokenSetting)
		if err != nil {
			return err
		}
		if replaced, err := result.RowsAffected(); err != nil {
			return err
		} else if replaced == 0 {
			return hub.ErrNotFound
		}
		return setMustChange(ctx, tx, mustChange)
	})
}

// Reset makes token the hub token whether or not the hub had one: it is for an
// operator who lost the token, so unlike Replace it needs no current token.
func (h *HubToken) Reset(ctx context.Context, token string, mustChange bool) error {
	return h.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO settings (name, value) VALUES ($1, $2)
			ON CONFLICT (name) DO UPDATE SET value = excluded.value`,
			hubTokenSetting, hashAccessKey(token)); err != nil {
			return err
		}
		return setMustChange(ctx, tx, mustChange)
	})
}

func setMustChange(ctx context.Context, tx *sql.Tx, mustChange bool) error {
	if !mustChange {
		_, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE name = $1`, hubTokenMustChangeSetting)
		return err
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO settings (name, value) VALUES ($1, 'true') ON CONFLICT (name) DO NOTHING`,
		hubTokenMustChangeSetting)
	return err
}

func (h *HubToken) inTx(ctx context.Context, work func(tx *sql.Tx) error) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit()
}

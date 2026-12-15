package sqlstore

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

const hubTokenSetting = "hubTokenHash"

// HubToken keeps a SHA-256 hash of the hub token in the settings table, so
// every hub process on the database knows the same token.
type HubToken struct {
	db *sql.DB
}

func NewHubToken(db *sql.DB) *HubToken {
	return &HubToken{db: db}
}

// IsSet tells whether the hub has a token.
func (h *HubToken) IsSet(ctx context.Context) (bool, error) {
	var found int
	err := h.db.QueryRowContext(ctx, `SELECT 1 FROM settings WHERE name = ?`, hubTokenSetting).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Verify returns hub.ErrUnauthorized unless token is the hub token. A hub without a token accepts none.
func (h *HubToken) Verify(ctx context.Context, token string) error {
	var want string
	err := h.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = ?`, hubTokenSetting).Scan(&want)
	if errors.Is(err, sql.ErrNoRows) {
		return hub.ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(want), []byte(hashAccessKey(token))) != 1 {
		return hub.ErrUnauthorized
	}
	return nil
}

// SetFirst gives a hub without a token its token, or returns hub.ErrAlreadyExists.
func (h *HubToken) SetFirst(ctx context.Context, token string) error {
	result, err := h.db.ExecContext(ctx,
		`INSERT INTO settings (name, value) VALUES (?, ?) ON CONFLICT (name) DO NOTHING`,
		hubTokenSetting, hashAccessKey(token))
	if err != nil {
		return err
	}
	if inserted, err := result.RowsAffected(); err != nil {
		return err
	} else if inserted == 0 {
		return hub.ErrAlreadyExists
	}
	return nil
}

// Replace puts a new token in place of the current one, or returns hub.ErrNotFound when there is none.
func (h *HubToken) Replace(ctx context.Context, token string) error {
	result, err := h.db.ExecContext(ctx, `UPDATE settings SET value = ? WHERE name = ?`, hashAccessKey(token), hubTokenSetting)
	if err != nil {
		return err
	}
	if replaced, err := result.RowsAffected(); err != nil {
		return err
	} else if replaced == 0 {
		return hub.ErrNotFound
	}
	return nil
}

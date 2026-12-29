package sqlstore

import (
	"context"
	"database/sql"
	"errors"
)

const externalAddressSetting = "externalAddress"

// Settings holds the hub settings that can change at run time. A setting that
// was never changed falls back to the value from the hub's config file.
type Settings struct {
	db                    *DB
	configExternalAddress string
}

// NewSettings returns the settings. configExternalAddress may be empty.
func NewSettings(db *DB, configExternalAddress string) *Settings {
	return &Settings{db: db, configExternalAddress: configExternalAddress}
}

// ExternalAddress returns the address member clusters reach the hub at, or ""
// when there is none. fromConfig tells whether it is the config file's value.
func (s *Settings) ExternalAddress(ctx context.Context) (address string, fromConfig bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = $1`, externalAddressSetting).Scan(&address)
	if errors.Is(err, sql.ErrNoRows) {
		return s.configExternalAddress, true, nil
	}
	return address, false, err
}

// ClearExternalAddress forgets the stored address, so the config file's value
// applies again: otherwise a changed chart value never reaches a hub whose address
// was once set at run time.
func (s *Settings) ClearExternalAddress(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE name = $1`, externalAddressSetting)
	return err
}

func (s *Settings) SetExternalAddress(ctx context.Context, address string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings (name, value) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`,
		externalAddressSetting, address)
	return err
}

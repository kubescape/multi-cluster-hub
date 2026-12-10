package sqlstore

import (
	"path/filepath"
	"testing"
)

func TestSettingsExternalAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	open := func(configValue string) *Settings {
		db, err := OpenSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := Migrate(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		return NewSettings(db, configValue)
	}
	check := func(s *Settings, wantAddress string, wantFromConfig bool) {
		t.Helper()
		address, fromConfig, err := s.ExternalAddress(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if address != wantAddress || fromConfig != wantFromConfig {
			t.Errorf("ExternalAddress() = %q, fromConfig %v; want %q, fromConfig %v", address, fromConfig, wantAddress, wantFromConfig)
		}
	}

	check(open(""), "", true)

	settings := open("https://from-config.example.com")
	check(settings, "https://from-config.example.com", true)

	if err := settings.SetExternalAddress(t.Context(), "https://first.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetExternalAddress(t.Context(), "https://second.example.com"); err != nil {
		t.Fatal(err)
	}
	check(settings, "https://second.example.com", false)

	// The stored setting survives a restart and wins over a new config value.
	check(open("https://new-config.example.com"), "https://second.example.com", false)
}

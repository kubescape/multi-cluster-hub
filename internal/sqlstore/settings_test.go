package sqlstore_test

import (
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

func TestSettingsExternalAddress(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		openDB := kind.New(t)
		open := func(configValue string) *sqlstore.Settings {
			db := openDB(t)
			if err := sqlstore.Migrate(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			return sqlstore.NewSettings(db, configValue)
		}
		check := func(s *sqlstore.Settings, wantAddress string, wantFromConfig bool) {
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
		restarted := open("https://new-config.example.com")
		check(restarted, "https://second.example.com", false)

		// Clearing it lets the config value apply again; clearing twice is no error.
		for range 2 {
			if err := restarted.ClearExternalAddress(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		check(restarted, "https://new-config.example.com", true)
	})
}

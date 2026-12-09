package sqlstore

import (
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
)

func TestCredentialStore(t *testing.T) {
	hubtest.CredentialStore(t, func(t *testing.T) hub.CredentialStore {
		return NewCredentialStore(openMigrated(t))
	})
}

func TestCredentialStoreKeepsNoAccessKey(t *testing.T) {
	db := openMigrated(t)
	accessKey, err := NewCredentialStore(db).Issue(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	var clusterID, hash string
	if err := db.QueryRowContext(t.Context(), `SELECT cluster_id, access_key_hash FROM credentials`).Scan(&clusterID, &hash); err != nil {
		t.Fatal(err)
	}
	if clusterID != "a" || hash == "" || strings.Contains(hash, accessKey) {
		t.Errorf("stored row = (%q, %q), want cluster a and a hash that is not the key", clusterID, hash)
	}
}

func TestCredentialStoreSurvivesReopen(t *testing.T) {
	path := t.TempDir() + "/hub.db"
	open := func() *CredentialStore {
		db, err := OpenSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := Migrate(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		return NewCredentialStore(db)
	}
	accessKey, err := open().Issue(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := open().Verify(t.Context(), "a", accessKey); err != nil {
		t.Errorf("Verify() after reopening the database: %v", err)
	}
}

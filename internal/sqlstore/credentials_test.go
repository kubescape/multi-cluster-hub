package sqlstore_test

import (
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

func TestCredentialStore(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		hubtest.CredentialStore(t, func(t *testing.T) hub.CredentialStore {
			return sqlstore.NewCredentialStore(sqlstoretest.Migrated(t, kind))
		})
	})
}

func TestCredentialStoreKeepsNoAccessKey(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		db := sqlstoretest.Migrated(t, kind)
		accessKey, err := sqlstore.NewCredentialStore(db).Issue(t.Context(), "a")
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
	})
}

func TestCredentialStoreSurvivesReopen(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		openDB := kind.New(t)
		open := func() *sqlstore.CredentialStore {
			db := openDB(t)
			if err := sqlstore.Migrate(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			return sqlstore.NewCredentialStore(db)
		}
		accessKey, err := open().Issue(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		if err := open().Verify(t.Context(), "a", accessKey); err != nil {
			t.Errorf("Verify() after reopening the database: %v", err)
		}
	})
}

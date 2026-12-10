package server

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
)

const testAccount = "11111111-2222-3333-4444-555555555555"

// newCredentials returns a credential store on a fresh SQLite file, and an access key for testAccount.
func newCredentials(t *testing.T) (*sqlstore.CredentialStore, *sql.DB, string) {
	t.Helper()
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	store := sqlstore.NewCredentialStore(db)
	accessKey, err := store.Issue(t.Context(), testAccount)
	if err != nil {
		t.Fatal(err)
	}
	return store, db, accessKey
}

func syncRequest(account, accessKey, cluster string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, synchronizerPath, nil)
	for name, value := range map[string]string{
		core.AccountHeader: account, core.AccessKeyHeader: accessKey, core.ClusterNameHeader: cluster,
	} {
		if value != "" {
			r.Header.Set(name, value)
		}
	}
	return r
}

func TestSyncAuthRejects(t *testing.T) {
	store, _, accessKey := newCredentials(t)
	otherKey, err := store.Issue(t.Context(), "another-account")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		request *http.Request
	}{
		{"no account", syncRequest("", accessKey, "prod")},
		{"no access key", syncRequest(testAccount, "", "prod")},
		{"no cluster name", syncRequest(testAccount, accessKey, "")},
		{"wrong access key", syncRequest(testAccount, "wrong", "prod")},
		{"another cluster's access key", syncRequest(testAccount, otherKey, "prod")},
		{"unknown account", syncRequest("unknown", accessKey, "prod")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Error("the request reached the sync endpoint")
			})
			rec := httptest.NewRecorder()
			syncAuth(store, next).ServeHTTP(rec, tt.request)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
		})
	}
}

func TestSyncAuthAdmitsWithAnIdentity(t *testing.T) {
	store, _, accessKey := newCredentials(t)
	var seen []domain.ClientIdentifier
	handler := syncAuth(store, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		id, _ := r.Context().Value(domain.ContextKeyClientIdentifier).(domain.ClientIdentifier)
		seen = append(seen, id)
	}))

	for range 2 {
		r := syncRequest(testAccount, accessKey, "prod")
		r.Header.Set(core.VersionHeader, "v0.0.196")
		r.Header.Set(core.HelmVersionHeader, "1.42.2")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	}

	if len(seen) != 2 {
		t.Fatalf("the sync endpoint saw %d requests, want 2", len(seen))
	}
	id := seen[0]
	if id.Account != testAccount || id.Cluster != "prod" || id.SyncVersion != "v0.0.196" || id.HelmVersion != "1.42.2" {
		t.Errorf("identity = %+v", id)
	}
	if id.ConnectionId == "" || id.ConnectionTime.IsZero() {
		t.Errorf("identity has no connection ID or time: %+v", id)
	}
	if id.ConnectionId == seen[1].ConnectionId {
		t.Errorf("two connections share the ID %q", id.ConnectionId)
	}
}

// A 401 makes the synchronizer client give up, so a broken store must not look like one.
func TestSyncAuthStoreFailureIsNotUnauthorized(t *testing.T) {
	store, db, accessKey := newCredentials(t)
	db.Close()
	rec := httptest.NewRecorder()
	syncAuth(store, http.NotFoundHandler()).ServeHTTP(rec, syncRequest(testAccount, accessKey, "prod"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestSyncRouteIsProtected(t *testing.T) {
	store, _, accessKey := newCredentials(t)
	handler := NewHandler(Options{
		Credentials:    store,
		NewSyncAdapter: func() adapters.Adapter { return adapters.NewMockAdapter(false) },
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, syncRequest("", "", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("without credentials: status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	// The recorder cannot become a websocket, so an admitted request still ends in an error.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, syncRequest(testAccount, accessKey, "prod"))
	if rec.Code == http.StatusUnauthorized {
		t.Error("valid credentials were rejected")
	}
}

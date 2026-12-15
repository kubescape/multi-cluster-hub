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

// testStores are real stores on a fresh SQLite file, with the cluster "prod"
// registered, an access key issued for it, and testHubToken set.
type testStores struct {
	credentials *sqlstore.CredentialStore
	registry    *sqlstore.Registry
	settings    *sqlstore.Settings
	tokens      *sqlstore.HubToken
	db          *sql.DB
	account     string
	accessKey   string
}

func newStores(t *testing.T) testStores {
	t.Helper()
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	registry, err := sqlstore.NewRegistry(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := registry.Add(t.Context(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	credentials := sqlstore.NewCredentialStore(db)
	accessKey, err := credentials.Issue(t.Context(), cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	return testStores{
		credentials: credentials, registry: registry, settings: sqlstore.NewSettings(db, "https://hub.example.com"),
		tokens: setHubTokenOn(t, db), db: db, account: string(cluster.ID), accessKey: accessKey,
	}
}

func syncRequest(account, accessKey, cluster string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, synchronizerPath, nil)
	r.Header.Set(core.VersionHeader, MinClientVersion)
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
	s := newStores(t)
	staging, err := s.registry.Add(t.Context(), "staging")
	if err != nil {
		t.Fatal(err)
	}
	stagingKey, err := s.credentials.Issue(t.Context(), staging.ID)
	if err != nil {
		t.Fatal(err)
	}
	unregisteredKey, err := s.credentials.Issue(t.Context(), "unregistered")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		request *http.Request
	}{
		{"no account", syncRequest("", s.accessKey, "prod")},
		{"no access key", syncRequest(s.account, "", "prod")},
		{"no cluster name", syncRequest(s.account, s.accessKey, "")},
		{"wrong access key", syncRequest(s.account, "wrong", "prod")},
		{"another cluster's access key", syncRequest(s.account, stagingKey, "prod")},
		{"unknown account", syncRequest("unknown", s.accessKey, "prod")},
		{"another cluster's name", syncRequest(s.account, s.accessKey, "staging")},
		{"a key for a cluster that is not registered", syncRequest("unregistered", unregisteredKey, "prod")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Error("the request reached the sync endpoint")
			})
			rec := httptest.NewRecorder()
			syncAuth(s.credentials, s.registry, next).ServeHTTP(rec, tt.request)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
		})
	}
}

func TestSyncAuthAdmitsWithAnIdentity(t *testing.T) {
	s := newStores(t)
	var seen []domain.ClientIdentifier
	handler := syncAuth(s.credentials, s.registry, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		id, _ := r.Context().Value(domain.ContextKeyClientIdentifier).(domain.ClientIdentifier)
		seen = append(seen, id)
	}))

	for range 2 {
		r := syncRequest(s.account, s.accessKey, "prod")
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
	if id.Account != s.account || id.Cluster != "prod" || id.SyncVersion != "v0.0.196" || id.HelmVersion != "1.42.2" {
		t.Errorf("identity = %+v", id)
	}
	if id.ConnectionId == "" || id.ConnectionTime.IsZero() {
		t.Errorf("identity has no connection ID or time: %+v", id)
	}
	if id.ConnectionId == seen[1].ConnectionId {
		t.Errorf("two connections share the ID %q", id.ConnectionId)
	}
}

// A 424 makes the synchronizer client give up and ask for an update.
func TestSyncAuthRejectsOldClients(t *testing.T) {
	s := newStores(t)
	tests := []struct {
		version string
		want    int
	}{
		{version: MinClientVersion, want: http.StatusOK},
		{version: "v0.0.196", want: http.StatusOK},
		{version: "v0.1.0", want: http.StatusOK},
		{version: "v0.0.174", want: http.StatusFailedDependency},
		{version: "v0.0.99", want: http.StatusFailedDependency},
		{version: MinClientVersion + "-rc1", want: http.StatusFailedDependency},
		{version: "0.0.196", want: http.StatusFailedDependency},
		{version: "invalid", want: http.StatusFailedDependency},
		{version: "", want: http.StatusFailedDependency},
	}
	for _, tt := range tests {
		t.Run("version "+tt.version, func(t *testing.T) {
			r := syncRequest(s.account, s.accessKey, "prod")
			r.Header.Set(core.VersionHeader, tt.version)
			rec := httptest.NewRecorder()
			syncAuth(s.credentials, s.registry, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(rec, r)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}

	// Wrong credentials come first: only a known cluster learns that it is too old.
	r := syncRequest(s.account, "wrong", "prod")
	r.Header.Set(core.VersionHeader, "v0.0.1")
	rec := httptest.NewRecorder()
	syncAuth(s.credentials, s.registry, http.NotFoundHandler()).ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("old client with wrong credentials: status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

// A 401 makes the synchronizer client give up, so a broken store must not look like one.
func TestSyncAuthStoreFailureIsNotUnauthorized(t *testing.T) {
	s := newStores(t)
	s.db.Close()
	rec := httptest.NewRecorder()
	syncAuth(s.credentials, s.registry, http.NotFoundHandler()).ServeHTTP(rec, syncRequest(s.account, s.accessKey, "prod"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestSyncRouteIsProtected(t *testing.T) {
	s := newStores(t)
	adapter, _ := hubAdapter(t, s)
	handler := NewHandler(Options{
		Credentials:    s.credentials,
		Registry:       s.registry,
		NewSyncAdapter: func() adapters.Adapter { return adapter },
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, syncRequest("", "", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("without credentials: status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	// The recorder cannot become a websocket, so an admitted request still ends in an error.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, syncRequest(s.account, s.accessKey, "prod"))
	if rec.Code == http.StatusUnauthorized {
		t.Error("valid credentials were rejected")
	}
}

package frameworks_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

const (
	latestURL = "https://releases.example/latest/download"
	taggedURL = "https://releases.example/download/"
)

// release is a catalogue whose one framework NSA has the given controls, each of which the catalogue has.
func release(version string, controls ...string) []byte {
	list := []frameworks.Control{}
	for _, id := range controls {
		list = append(list, frameworks.Control{ID: id, Name: "control " + id, Severity: "High"})
	}
	ids, _ := json.Marshal(controls)
	all, _ := json.Marshal(list)
	return fmt.Appendf(nil, `{"version":"regolibrary/%s","frameworks":[{"name":"NSA","controls":%s}],"controls":%s}`, version, ids, all)
}

// loader stands in for the releases: version "" is the latest one. It counts its calls.
type loader struct {
	mu       sync.Mutex
	latest   string
	releases map[string][]byte
	fail     error
	calls    atomic.Int32
}

func newLoader() *loader {
	return &loader{latest: "v0.0.2", releases: map[string][]byte{
		"v0.0.0": release("v0.0.0", "C-0001"),
		"v0.0.2": release("v0.0.2", "C-0001", "C-0099"),
		"v0.0.3": release("v0.0.3", "C-0002"),
		"broken": []byte(`{"version":"regolibrary/v0.0.4","frameworks":[]}`),
	}}
}

func (l *loader) load(_ context.Context, version string) (hub.Catalogue, error) {
	l.calls.Add(1)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return hub.Catalogue{}, l.fail
	}
	url := latestURL
	if version == "" {
		version = l.latest
	} else {
		url = taggedURL + version
	}
	return hub.Catalogue{Version: "regolibrary/" + version, URL: url, Data: l.releases[version]}, nil
}

func (l *loader) set(latest string, fail error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.latest, l.fail = latest, fail
}

func loadingService(t *testing.T, db *sqlstore.DB, l *loader, latest string) *frameworks.Service {
	t.Helper()
	service, err := frameworks.NewLoading(sqlstore.NewFrameworkStore(db), fixture(t), frameworks.Options{
		Catalogues: sqlstore.NewCatalogueStore(db), Load: l.load, TakesVersion: true, LatestURL: latest, CheckEvery: time.Nanosecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func inUse(t *testing.T, service *frameworks.Service) *frameworks.Catalogue {
	t.Helper()
	c, err := service.Catalogue(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestReloadKeepsCustomFrameworks(t *testing.T) {
	db := sqlstoretest.Migrated(t, sqlstoretest.SQLite)
	service, ctx := loadingService(t, db, newLoader(), latestURL), t.Context()
	if c := inUse(t, service); !c.Bundled || c.Version != "regolibrary/v0.0.1" {
		t.Fatalf("Catalogue() before a load = %+v, want the bundled one", c)
	}
	custom, err := service.Create(ctx, "Ours", "", []string{"C-0099", "C-0001"})
	if err != nil {
		t.Fatal(err)
	}
	if unknown := inUse(t, service).UnknownControls(custom); !reflect.DeepEqual(unknown, []string{"C-0099"}) {
		t.Errorf("UnknownControls() with the bundled catalogue = %v, want [C-0099]", unknown)
	}

	before := time.Now()
	c, replaced, err := service.Reload(ctx, "")
	if err != nil || !replaced || c.Bundled || c.Version != "regolibrary/v0.0.2" || c.URL != latestURL ||
		c.Generation != 1 || c.LoadedAt.Before(before.Add(-time.Second)) {
		t.Fatalf("Reload() = %+v, %v, %v; want v0.0.2 loaded from %s", c, replaced, err, latestURL)
	}
	list, err := service.Frameworks(ctx)
	if err != nil || !reflect.DeepEqual(names(list), []string{"NSA", "Ours"}) {
		t.Errorf("Frameworks() after the reload = %v, %v; want NSA of the release and Ours", names(list), err)
	}
	if unknown := c.UnknownControls(custom); len(unknown) != 0 {
		t.Errorf("UnknownControls() after the reload = %v, want none", unknown)
	}
	if ids, err := service.CatalogueControlIDs(ctx); err != nil || !reflect.DeepEqual(ids, []string{"C-0001", "C-0099"}) {
		t.Errorf("CatalogueControlIDs() = %v, %v", ids, err)
	}
	if _, err := service.Create(ctx, "MITRE", "", []string{"C-0001"}); err != nil {
		t.Errorf("Create() of a name the loaded catalogue no longer has: %v", err)
	}
	if _, replaced, err := service.Reload(ctx, ""); err != nil || replaced {
		t.Errorf("a second Reload() of the same release = %v, %v; want no replacement", replaced, err)
	}
	if c, _, err := service.Reload(ctx, "v0.0.3"); err != nil || c.Version != "regolibrary/v0.0.3" || c.URL != taggedURL+"v0.0.3" || c.Generation != 2 {
		t.Errorf("Reload(v0.0.3) = %+v, %v", c, err)
	}
}

func TestFailover(t *testing.T) {
	ctx := t.Context()

	t.Run("a failed reload keeps the catalogue in use", func(t *testing.T) {
		l := newLoader()
		service := loadingService(t, sqlstoretest.Migrated(t, sqlstoretest.SQLite), l, latestURL)
		if _, _, err := service.Reload(ctx, ""); err != nil {
			t.Fatal(err)
		}
		l.set("v0.0.3", errors.New("connection refused"))
		var loadErr *frameworks.LoadError
		if _, _, err := service.Reload(ctx, ""); !errors.As(err, &loadErr) || loadErr.Error() != "cannot load the regolibrary catalogue: connection refused" {
			t.Errorf("Reload() of an unreachable release error = %v, want a LoadError", err)
		}
		l.set("broken", nil)
		if _, _, err := service.Reload(ctx, ""); !errors.As(err, &loadErr) {
			t.Errorf("Reload() of a broken release error = %v, want a LoadError", err)
		}
		if c := inUse(t, service); c.Version != "regolibrary/v0.0.2" || c.Generation != 1 {
			t.Errorf("Catalogue() after failed reloads = %+v, want v0.0.2 still", c)
		}
	})

	t.Run("a stored catalogue that does not parse", func(t *testing.T) {
		db := sqlstoretest.Migrated(t, sqlstoretest.SQLite)
		if _, err := sqlstore.NewCatalogueStore(db).Put(ctx, hub.Catalogue{Version: "regolibrary/v9.9.9", URL: latestURL, Data: []byte(`{`)}); err != nil {
			t.Fatal(err)
		}
		if c := inUse(t, loadingService(t, db, newLoader(), latestURL)); !c.Bundled {
			t.Errorf("Catalogue() over a broken stored one = %+v, want the bundled one", c)
		}
	})

	t.Run("an older release from the default URL gives way to the bundled one", func(t *testing.T) {
		l := newLoader()
		l.set("v0.0.0", nil)
		db := sqlstoretest.Migrated(t, sqlstoretest.SQLite)
		service := loadingService(t, db, l, latestURL)
		if c, replaced, err := service.Reload(ctx, ""); err != nil || !replaced || !c.Bundled {
			t.Errorf("Reload() of a latest release older than the bundled one = %+v, %v, %v; want the bundled one", c, replaced, err)
		}
		if c := inUse(t, loadingService(t, db, l, "")); c.Bundled {
			t.Errorf("Catalogue() with a URL from the config = %+v, want the loaded one", c)
		}
		if c, _, err := service.Reload(ctx, "v0.0.0"); err != nil || c.Bundled || c.Version != "regolibrary/v0.0.0" {
			t.Errorf("Reload(v0.0.0) = %+v, %v; want the release the user asked for", c, err)
		}
	})
}

func TestLoadingOff(t *testing.T) {
	db := sqlstoretest.Migrated(t, sqlstoretest.SQLite)
	l := newLoader()
	if _, _, err := loadingService(t, db, l, latestURL).Reload(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	calls := l.calls.Load()
	service, err := frameworks.NewLoading(sqlstore.NewFrameworkStore(db), fixture(t), frameworks.Options{Load: l.load})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Reload(t.Context(), ""); !errors.Is(err, frameworks.ErrLoadingOff) {
		t.Errorf("Reload() with loading off error = %v, want ErrLoadingOff", err)
	}
	if c := inUse(t, service); service.Loading() || !c.Bundled {
		t.Errorf("Catalogue() with loading off = %+v, want the bundled one over the stored one", c)
	}
	if l.calls.Load() != calls {
		t.Error("the service loaded a release with loading off")
	}
}

func TestReloadChecksTheVersion(t *testing.T) {
	db := sqlstoretest.Migrated(t, sqlstoretest.SQLite)
	l := newLoader()
	pinned, err := frameworks.NewLoading(sqlstore.NewFrameworkStore(db), fixture(t), frameworks.Options{
		Catalogues: sqlstore.NewCatalogueStore(db), Load: l.load,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		service *frameworks.Service
		version string
	}{{loadingService(t, db, l, latestURL), "latest"}, {loadingService(t, db, l, latestURL), "v2"}, {pinned, "v0.0.3"}} {
		_, _, err := test.service.Reload(t.Context(), test.version)
		invalid(t, err, "Reload("+test.version+")")
	}
	if l.calls.Load() != 0 {
		t.Errorf("the refused reloads loaded %d times", l.calls.Load())
	}
}

// Every hub process scores with what another one stored, and two reloads at once leave one release on all.
func TestProcessesShareTheCatalogue(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		open := kind.New(t)
		first, second := open(t), open(t)
		if err := sqlstore.Migrate(t.Context(), first); err != nil {
			t.Fatal(err)
		}
		l := newLoader()
		a, b := loadingService(t, first, l, latestURL), loadingService(t, second, l, latestURL)
		if c := inUse(t, b); !c.Bundled {
			t.Fatalf("second process before a load = %+v", c)
		}
		if _, _, err := a.Reload(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		if c := inUse(t, b); c.Version != "regolibrary/v0.0.2" {
			t.Errorf("second process after the first one loaded = %s, want regolibrary/v0.0.2", c.Version)
		}

		for round := range 5 {
			var wg sync.WaitGroup
			for i, service := range []*frameworks.Service{a, b, a, b} {
				wg.Go(func() {
					if _, _, err := service.Reload(t.Context(), []string{"v0.0.2", "v0.0.3"}[(i+round)%2]); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			ca, cb := inUse(t, a), inUse(t, b)
			if ca.Version != cb.Version || ca.Generation != cb.Generation {
				t.Errorf("round %d: the processes use %s (%d) and %s (%d)", round, ca.Version, ca.Generation, cb.Version, cb.Generation)
			}
			list, err := b.Frameworks(t.Context())
			if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0].ControlIDs, ca.ControlIDs()) {
				t.Errorf("round %d: frameworks %+v, %v; want those of %s", round, list, err, ca.Version)
			}
		}
	})
}

package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/config"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/regolibrary"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

func catalogueService(t *testing.T, cfg config.Catalogue) *frameworks.Service {
	t.Helper()
	db := sqlstoretest.Migrated(t, sqlstoretest.SQLite)
	service, err := frameworks.NewLoading(sqlstore.NewFrameworkStore(db), frameworks.Regolibrary, catalogueOptions(cfg, db))
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// An air-gapped hub calls out to nothing, also at start and on a reload.
func TestCatalogueLoadingOff(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()
	service := catalogueService(t, config.Catalogue{Load: false, URL: server.URL})
	loadCatalogue(t.Context(), service)
	if _, _, err := service.Reload(t.Context(), ""); !errors.Is(err, frameworks.ErrLoadingOff) || service.Loading() {
		t.Errorf("Reload() with loading off error = %v, want ErrLoadingOff", err)
	}
	if requests.Load() != 0 {
		t.Errorf("the hub made %d requests with loading off", requests.Load())
	}
}

// A load at start that fails leaves the hub on the bundled catalogue.
func TestCatalogueLoadAtStartFails(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	service := catalogueService(t, config.Catalogue{Load: true, URL: server.URL})
	loadCatalogue(t.Context(), service)
	if c, err := service.Catalogue(t.Context()); err != nil || !c.Bundled || !service.Loading() {
		t.Errorf("Catalogue() after a failed load = %+v, %v; want the bundled one", c, err)
	}
}

func TestCatalogueOptions(t *testing.T) {
	db := sqlstoretest.Migrated(t, sqlstoretest.SQLite)
	if opts := catalogueOptions(config.Catalogue{Load: true}, db); opts.LatestURL != regolibrary.LatestURL || !opts.TakesVersion {
		t.Errorf("options of the default URL = %+v", opts)
	}
	if opts := catalogueOptions(config.Catalogue{Load: true, URL: "https://mirror.example/v2.0.39"}, db); opts.LatestURL != "" || opts.TakesVersion {
		t.Errorf("options of a configured URL = %+v", opts)
	}
}

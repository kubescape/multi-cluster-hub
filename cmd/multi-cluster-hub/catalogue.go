package main

import (
	"context"
	"strconv"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/config"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/regolibrary"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
)

// catalogueOptions turns loading the regolibrary catalogue on as the config says. Off, nothing is loaded.
func catalogueOptions(cfg config.Catalogue, db *sqlstore.DB) frameworks.Options {
	if !cfg.Load {
		return frameworks.Options{}
	}
	source := regolibrary.Source{URL: cfg.URL}
	latestURL := ""
	if source.URL == "" {
		source.URL, latestURL = regolibrary.LatestURL, regolibrary.LatestURL
	}
	return frameworks.Options{
		Catalogues:   sqlstore.NewCatalogueStore(db),
		Load:         source.Load,
		TakesVersion: regolibrary.TakesVersion(source.URL),
		LatestURL:    latestURL,
	}
}

// loadCatalogue loads the catalogue of the configured URL at start. A failure leaves the stored or the bundled one.
func loadCatalogue(ctx context.Context, service *frameworks.Service) {
	catalogue, replaced, err := service.Reload(ctx, "")
	if err != nil {
		logger.L().Warning("cannot load the regolibrary catalogue at start; the hub keeps the one it has", helpers.Error(err))
		return
	}
	logger.L().Info("regolibrary catalogue loaded at start", helpers.String("version", catalogue.Version),
		helpers.String("bundled", strconv.FormatBool(catalogue.Bundled)), helpers.String("url", catalogue.URL),
		helpers.String("replaced", strconv.FormatBool(replaced)))
}

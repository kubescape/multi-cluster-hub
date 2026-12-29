package server

import (
	"context"
	"net/http"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/views"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// metrics answers a scrape with the hub's state at that moment.
func metrics(registry hub.Registry, objects Objects, vulnerabilities *views.Vulnerabilities, compliance *views.Compliance, catalogues *frameworks.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		gauges, err := hubGauges(r.Context(), registry, objects, vulnerabilities, compliance, catalogues)
		if err != nil {
			logger.L().Error("cannot read the metrics", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the metrics")
			return
		}
		promhttp.HandlerFor(gauges, promhttp.HandlerOpts{}).ServeHTTP(w, r)
	}
}

// unixSeconds keeps the milliseconds of a time, which Prometheus wants as a fraction.
func unixSeconds(t time.Time) float64 {
	return float64(t.UnixMilli()) / 1000
}

// hubGauges returns the gauges that api/openapi.yaml lists. A series is left
// out while the hub does not know its value.
func hubGauges(ctx context.Context, registry hub.Registry, objects Objects, vulnerabilities *views.Vulnerabilities, compliance *views.Compliance, catalogues *frameworks.Service) (*prometheus.Registry, error) {
	gauges := prometheus.NewRegistry()
	gauge := func(name, help string, labels ...string) *prometheus.GaugeVec {
		vec := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, labels)
		gauges.MustRegister(vec)
		return vec
	}
	connected := gauge("kubescape_hub_cluster_connected", "1 when the cluster has a live connection to the hub, else 0.", "cluster")
	lastSeen := gauge("kubescape_hub_cluster_last_seen_timestamp_seconds", "Unix time the cluster was last heard from.", "cluster")
	dataAsOf := gauge("kubescape_hub_cluster_data_timestamp_seconds", "Unix time of the cluster's newest synced object.", "cluster")
	all := gauge("kubescape_hub_vulnerabilities", "All vulnerabilities of the cluster's workload containers.", "cluster", "severity")
	relevant := gauge("kubescape_hub_relevant_vulnerabilities", "Vulnerabilities of the cluster's workload containers in code that was loaded at runtime.", "cluster", "severity")
	complianceScore := gauge("kubescape_hub_compliance_score", "Compliance score of a cluster for a framework.", "cluster", "framework")
	catalogueInfo := gauge("kubescape_hub_regolibrary_catalogue_info", "1 for the regolibrary catalogue in use: bundled with the hub, or loaded from url.", "version", "source", "url")
	catalogueLoaded := gauge("kubescape_hub_regolibrary_catalogue_loaded_timestamp_seconds", "Unix time the catalogue in use was loaded, unless it is the bundled one.")

	if catalogues != nil {
		catalogue, err := catalogues.Catalogue(ctx)
		if err != nil {
			return nil, err
		}
		if catalogue.Bundled {
			catalogueInfo.WithLabelValues(catalogue.Version, "bundled", "").Set(1)
		} else {
			catalogueInfo.WithLabelValues(catalogue.Version, "loaded", catalogue.URL).Set(1)
			catalogueLoaded.WithLabelValues().Set(unixSeconds(catalogue.LoadedAt))
		}
	}

	clusters, err := registry.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, cluster := range clusters {
		connected.WithLabelValues(cluster.Name).Set(0)
		if cluster.Connected {
			connected.WithLabelValues(cluster.Name).Set(1)
		}
		if !cluster.LastSeen.IsZero() {
			lastSeen.WithLabelValues(cluster.Name).Set(unixSeconds(cluster.LastSeen))
		}
		newest, err := objects.NewestSync(ctx, cluster.ID)
		if err != nil {
			return nil, err
		}
		if !newest.IsZero() {
			dataAsOf.WithLabelValues(cluster.Name).Set(unixSeconds(newest))
		}
	}
	totals, err := vulnerabilities.Totals(ctx, views.Filter{})
	if err != nil {
		return nil, err
	}
	for _, total := range totals {
		for severity, count := range total.Counts {
			all.WithLabelValues(total.Cluster, severity).Set(float64(count.All))
			relevant.WithLabelValues(total.Cluster, severity).Set(float64(count.Relevant))
		}
	}
	complianceTotals, err := compliance.Summaries(ctx, views.Filter{}, nil)
	if err != nil {
		return nil, err
	}
	for _, cluster := range complianceTotals {
		for _, framework := range cluster.Frameworks {
			complianceScore.WithLabelValues(cluster.Cluster, framework.Name).Set(framework.Score)
		}
	}
	return gauges, nil
}

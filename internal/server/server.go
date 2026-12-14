// Package server holds the hub's HTTP server.
package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	v3 "github.com/kubescape/backend/pkg/servicediscovery/v3"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/views"
	"github.com/kubescape/multi-cluster-hub/ui"
	"github.com/kubescape/synchronizer/adapters"
)

const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 30 * time.Second
)

// Options holds what the routes need.
type Options struct {
	Settings        Settings
	Credentials     hub.CredentialStore
	Registry        hub.Registry
	Objects         Objects
	Ingester        hub.Ingester
	Compliance      *views.Compliance
	Vulnerabilities *views.Vulnerabilities
	Workloads       *views.Workloads
	// NewSyncAdapter returns the adapter for one sync connection.
	NewSyncAdapter func() adapters.Adapter
	// SyncMessageLog turns the debug mode on: it gets one JSON line for every
	// sync message the hub receives and sends.
	SyncMessageLog io.Writer
}

func NewHandler(opts Options) http.Handler {
	var messages *messageLog
	if opts.SyncMessageLog != nil {
		messages = &messageLog{out: opts.SyncMessageLog}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.Handle("GET "+v3.ServiceDiscoveryPathV3, serviceDiscovery(opts.Settings))
	mux.Handle("GET "+synchronizerPath, syncAuth(opts.Credentials, opts.Registry, syncHandler(opts.NewSyncAdapter, messages)))
	mux.Handle("GET /api/v1/settings", getSettings(opts.Settings))
	mux.Handle("PUT /api/v1/settings", updateSettings(opts.Settings))
	mux.Handle("GET /api/v1/clusters", listClusters(opts.Registry, opts.Objects))
	mux.Handle("POST /api/v1/clusters", addCluster(opts.Registry, opts.Credentials, opts.Settings))
	mux.Handle("DELETE /api/v1/clusters/{cluster}", removeCluster(opts.Registry, opts.Credentials, opts.Ingester))
	mux.Handle("GET /api/v1/raw/{cluster}/{group}/{version}/{resource}", listObjects(opts.Registry, opts.Objects))
	mux.Handle("GET /api/v1/raw/{cluster}/{group}/{version}/{resource}/{name}", getObject(opts.Registry, opts.Objects))
	mux.Handle("GET /api/v1/vulnerabilities", listVulnerabilityTotals(opts.Vulnerabilities))
	mux.Handle("GET /api/v1/vulnerabilities/workloads", listWorkloadVulnerabilities(opts.Vulnerabilities))
	mux.Handle("GET /api/v1/compliance", listCompliance(opts.Compliance))
	mux.Handle("GET /api/v1/workloads/{name}", getWorkload(opts.Workloads))
	mux.Handle("GET /api/v1/filters", listFilterOptions(opts.Workloads))
	mux.Handle("GET /metrics", metrics(opts.Registry, opts.Objects, opts.Vulnerabilities, opts.Compliance))
	mux.Handle("GET /", http.FileServerFS(ui.Files))
	return mux
}

// Run serves handler on listener until ctx is cancelled, then shuts down gracefully.
func Run(ctx context.Context, listener net.Listener, handler http.Handler) error {
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

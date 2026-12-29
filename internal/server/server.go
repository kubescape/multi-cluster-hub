// Package server holds the hub's HTTP server.
package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"time"

	v3 "github.com/kubescape/backend/pkg/servicediscovery/v3"
	"github.com/kubescape/multi-cluster-hub/api"
	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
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
	Frameworks      *frameworks.Service
	Vulnerabilities *views.Vulnerabilities
	Workloads       *views.Workloads
	// DefaultPassInterval is the reconciliation interval of clusters without their own.
	DefaultPassInterval time.Duration
	// HubToken protects every route that is not in openRoutes.
	HubToken HubToken
	// MetricsWithoutToken opens /metrics.
	MetricsWithoutToken bool
	// NewSyncAdapter returns the adapter for one sync connection.
	NewSyncAdapter func() adapters.Adapter
	// StoreCheck fails while the object store does. The sync endpoint then answers 503. Nil checks nothing.
	StoreCheck func(ctx context.Context) error
	// SyncMessageLog turns the debug mode on: it gets one JSON line for every
	// sync message the hub receives and sends.
	SyncMessageLog io.Writer
}

const (
	metricsRoute  = "GET /metrics"
	setTokenRoute = "PUT /api/v1/token"
)

// openRoutes answer without the hub token. Every other route needs it.
// The sync route checks a member cluster's own credentials, and setTokenRoute
// asks for the hub token itself once the hub has one.
var openRoutes = []string{
	"GET " + v3.ServiceDiscoveryPathV3,
	"GET " + synchronizerPath,
	"GET /healthz",
	"GET /api/v1/token",
	setTokenRoute,
	"GET /api/v1/openapi.yaml",
	"GET /api/v1/openapi.json",
	"GET /",
}

// route is a pattern of the mux and what serves it.
type route struct {
	pattern string
	handler http.Handler
}

// routes lists every route of the hub. NewHandler serves nothing else.
func routes(opts Options) []route {
	var messages *messageLog
	if opts.SyncMessageLog != nil {
		messages = &messageLog{out: opts.SyncMessageLog}
	}
	return []route{
		{"GET /healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("ok"))
		})},
		{"GET " + v3.ServiceDiscoveryPathV3, serviceDiscovery(opts.Settings)},
		{"GET " + synchronizerPath, syncAuth(opts.Credentials, opts.Registry, opts.StoreCheck, syncHandler(opts.NewSyncAdapter, opts.Registry, messages))},
		{"GET /api/v1/token", getHubTokenStatus(opts.HubToken)},
		{setTokenRoute, setHubToken(opts.HubToken)},
		{"GET /api/v1/settings", getSettings(opts.Settings)},
		{"PUT /api/v1/settings", updateSettings(opts.Settings)},
		{"GET /api/v1/clusters", listClusters(opts.Registry, opts.Objects, opts.DefaultPassInterval)},
		{"POST /api/v1/clusters", addCluster(opts.Registry, opts.Credentials, opts.Settings, opts.DefaultPassInterval)},
		{"PATCH /api/v1/clusters/{cluster}", updateCluster(opts.Registry, opts.Objects, opts.DefaultPassInterval)},
		{"DELETE /api/v1/clusters/{cluster}", removeCluster(opts.Registry, opts.Credentials, opts.Ingester)},
		{"GET /api/v1/raw/{cluster}/{group}/{version}/{resource}", listObjects(opts.Registry, opts.Objects)},
		{"GET /api/v1/raw/{cluster}/{group}/{version}/{resource}/{name}", getObject(opts.Registry, opts.Objects)},
		{"GET /api/v1/vulnerabilities", listVulnerabilityTotals(opts.Vulnerabilities)},
		{"GET /api/v1/vulnerabilities/workloads", listWorkloadVulnerabilities(opts.Vulnerabilities)},
		{"GET /api/v1/compliance", listCompliance(opts.Compliance)},
		{"GET /api/v1/frameworks", listFrameworks(opts.Frameworks)},
		{"POST /api/v1/frameworks", createFramework(opts.Frameworks)},
		{"POST /api/v1/frameworks/import", importFramework(opts.Frameworks)},
		{"GET /api/v1/frameworks/{framework}", getFramework(opts.Frameworks)},
		{"PUT /api/v1/frameworks/{framework}", replaceFramework(opts.Frameworks)},
		{"DELETE /api/v1/frameworks/{framework}", deleteFramework(opts.Frameworks)},
		{"GET /api/v1/controls", listControls(opts.Frameworks)},
		{"POST /api/v1/controls/reload", reloadCatalogue(opts.Frameworks)},
		{"GET /api/v1/workloads/{name}", getWorkload(opts.Workloads)},
		{"GET /api/v1/filters", listFilterOptions(opts.Workloads)},
		{"GET /api/v1/openapi.yaml", document("application/yaml", api.OpenAPI)},
		{"GET /api/v1/openapi.json", document("application/json", api.OpenAPIJSON)},
		{metricsRoute, metrics(opts.Registry, opts.Objects, opts.Vulnerabilities, opts.Compliance, opts.Frameworks)},
		{"GET /", uiHeaders(http.FileServerFS(ui.Files))},
	}
}

// uiContentSecurityPolicy lets the UI's pages load only the hub's own files, so that
// text from a member cluster that escaped the page's escaping still cannot run.
const uiContentSecurityPolicy = "default-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// uiHeaders keeps the UI's pages from running foreign code and from being framed by another site.
func uiHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", uiContentSecurityPolicy)
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// document serves fixed content.
func document(contentType string, content []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(content)
	})
}

func NewHandler(opts Options) http.Handler {
	mux := http.NewServeMux()
	for _, route := range routes(opts) {
		handler := route.handler
		open := slices.Contains(openRoutes, route.pattern) || (opts.MetricsWithoutToken && route.pattern == metricsRoute)
		if !open {
			handler = requireHubToken(opts.HubToken, handler)
		}
		mux.Handle(route.pattern, handler)
	}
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

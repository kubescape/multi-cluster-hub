// Package server holds the hub's HTTP server.
package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	v3 "github.com/kubescape/backend/pkg/servicediscovery/v3"
)

const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 30 * time.Second
)

// NewHandler returns the hub's routes. externalAddress may be empty.
func NewHandler(externalAddress string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.Handle("GET "+v3.ServiceDiscoveryPathV3, serviceDiscovery(externalAddress))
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

package server

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// heardInterval limits how often a busy connection updates the cluster's last-seen time.
const heardInterval = 10 * time.Second

// heardConn records the cluster as heard from whenever bytes arrive. It sees the
// client's pings, which the synchronizer's server core drops before the adapter.
type heardConn struct {
	net.Conn
	ctx      context.Context
	registry hub.Registry
	cluster  hub.ClusterID
	mu       sync.Mutex
	last     time.Time
}

func newHeardConn(ctx context.Context, conn net.Conn, registry hub.Registry, cluster hub.ClusterID) net.Conn {
	return &heardConn{Conn: conn, ctx: ctx, registry: registry, cluster: cluster}
}

func (c *heardConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.heard()
	}
	return n, err
}

func (c *heardConn) heard() {
	c.mu.Lock()
	if time.Since(c.last) < heardInterval {
		c.mu.Unlock()
		return
	}
	c.last = time.Now()
	c.mu.Unlock()
	// A removed cluster's connection is closing; there is nothing to record.
	if err := c.registry.Touch(c.ctx, c.cluster); err != nil && !errors.Is(err, hub.ErrNotFound) && c.ctx.Err() == nil {
		logger.L().Warning("cannot record that a cluster was heard from", helpers.String("account", string(c.cluster)), helpers.Error(err))
	}
}

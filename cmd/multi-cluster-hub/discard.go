package main

import (
	"context"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// discardIngester stores nothing. It stands in until the real ingester exists,
// so that member clusters can already connect.
type discardIngester struct{}

var _ hub.Ingester = discardIngester{}

func (discardIngester) Put(context.Context, hub.ObjectKey, []byte) error { return nil }

func (discardIngester) Patch(context.Context, hub.ObjectKey, string, []byte) error {
	return hub.ErrNotFound
}

func (discardIngester) Delete(context.Context, hub.ObjectKey) error { return nil }

func (discardIngester) Get(context.Context, hub.ObjectKey) ([]byte, error) {
	return nil, hub.ErrNotFound
}

func (discardIngester) Stat(context.Context, hub.ObjectKey) (hub.ObjectMeta, error) {
	return hub.ObjectMeta{}, hub.ErrNotFound
}

func (discardIngester) List(context.Context, hub.ClusterID, hub.Kind) ([]hub.ObjectMeta, error) {
	return nil, nil
}

func (discardIngester) Counts(context.Context, hub.ClusterID) (map[hub.Kind]int, error) {
	return map[hub.Kind]int{}, nil
}

func (discardIngester) Purge(context.Context, hub.ClusterID) error { return nil }

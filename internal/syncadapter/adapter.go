// Package syncadapter connects the synchronizer's server core to the hub.
package syncadapter

import (
	"context"
	"errors"
	"fmt"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/domain"
	"github.com/kubescape/synchronizer/utils"
)

// Adapter turns the messages of one sync connection into Ingester calls.
// The hub is read-only: it never sends an object to a member cluster.
type Adapter struct {
	ingester  hub.Ingester
	client    domain.ClientIdentifier
	callbacks domain.Callbacks
}

var _ adapters.Adapter = (*Adapter)(nil)

// New returns the adapter for one connection.
func New(ingester hub.Ingester) *Adapter {
	return &Adapter{ingester: ingester}
}

// RegisterCallbacks is called once, before Start, with the connection's context.
func (a *Adapter) RegisterCallbacks(ctx context.Context, callbacks domain.Callbacks) {
	a.client = utils.ClientIdentifierFromContext(ctx)
	a.callbacks = callbacks
}

func (a *Adapter) Callbacks(context.Context) (domain.Callbacks, error) {
	return a.callbacks, nil
}

func (a *Adapter) Start(context.Context) error { return nil }

func (a *Adapter) Stop(context.Context) error { return nil }

func (a *Adapter) IsRelated(_ context.Context, id domain.ClientIdentifier) bool {
	return id.Account == a.client.Account && id.Cluster == a.client.Cluster
}

func (a *Adapter) key(id domain.KindName) (hub.ObjectKey, error) {
	if id.Kind == nil {
		return hub.ObjectKey{}, fmt.Errorf("object %q has no kind", id.Name)
	}
	return hub.ObjectKey{
		Cluster:   hub.ClusterID(a.client.Account),
		Kind:      hub.Kind{Group: id.Kind.Group, Version: id.Kind.Version, Resource: id.Kind.Resource},
		Namespace: id.Namespace,
		Name:      id.Name,
	}, nil
}

func (a *Adapter) PutObject(ctx context.Context, id domain.KindName, _ string, object []byte) error {
	key, err := a.key(id)
	if err != nil {
		return err
	}
	return a.ingester.Put(ctx, key, object)
}

func (a *Adapter) DeleteObject(ctx context.Context, id domain.KindName) error {
	key, err := a.key(id)
	if err != nil {
		return err
	}
	return a.ingester.Delete(ctx, key)
}

// VerifyObject does not ask for missing or changed objects yet.
func (a *Adapter) VerifyObject(context.Context, domain.KindName, string) error {
	return nil
}

// PatchObject does not apply patches yet.
func (a *Adapter) PatchObject(context.Context, domain.KindName, string, []byte) error {
	return nil
}

func (a *Adapter) GetObject(context.Context, domain.KindName, []byte) error {
	return errors.New("the hub does not send objects to member clusters")
}

func (a *Adapter) Batch(context.Context, domain.Kind, domain.BatchType, domain.BatchItems) error {
	return errors.New("the hub does not accept batches")
}

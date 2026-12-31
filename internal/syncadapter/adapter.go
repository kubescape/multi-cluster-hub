// Package syncadapter connects the synchronizer's server core to the hub.
package syncadapter

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/synchronizer/adapters"
	"github.com/kubescape/synchronizer/domain"
	"github.com/kubescape/synchronizer/utils"
)

// emptyObject is the base of every request for an object: the cluster then sends the whole
// object. Without a base it may send a patch against a copy the hub does not have, or nothing.
var emptyObject = []byte(`{}`)

// Options tune an adapter.
type Options struct {
	// PassInterval is the time between two passes over a connected cluster: a
	// reconciliation and a sweep. Zero leaves only the pass at connect. A cluster's
	// own interval in the registry replaces it.
	PassInterval time.Duration
	// RecheckInterval is how often the adapter reads the cluster's own interval
	// again, so that a change applies while connected. Zero means a minute.
	RecheckInterval time.Duration
	// Sweep removes the leftovers of a cluster in the object store. Nil skips it.
	Sweep func(ctx context.Context, cluster hub.ClusterID) error
}

// Adapter turns the messages of one sync connection into Ingester calls and
// reports the connection to the Registry.
// The hub is read-only: it asks a member cluster for objects and for
// reconciliation, and never sends an object.
type Adapter struct {
	ingester        hub.Ingester
	registry        hub.Registry
	opts            Options
	client          domain.ClientIdentifier
	callbacks       domain.Callbacks
	closeConnection func()
	paused          atomic.Bool

	// The server core calls Stop from its sending goroutine when a send fails,
	// which can be while Start still reconciles.
	mu         sync.Mutex
	stopped    bool
	stopPasses context.CancelFunc
}

// errPaused answers the messages that arrive after a failed write, until the connection is closed.
var errPaused = errors.New("the stream is paused: a write failed in the stores")

var _ adapters.Adapter = (*Adapter)(nil)

// New returns the adapter for one connection.
func New(ingester hub.Ingester, registry hub.Registry, opts Options) *Adapter {
	return &Adapter{ingester: ingester, registry: registry, opts: opts}
}

// RegisterCallbacks is called once, before Start, with the connection's context.
func (a *Adapter) RegisterCallbacks(ctx context.Context, callbacks domain.Callbacks) {
	a.client = utils.ClientIdentifierFromContext(ctx)
	a.callbacks = callbacks
}

func (a *Adapter) Callbacks(context.Context) (domain.Callbacks, error) {
	return a.callbacks, nil
}

func (a *Adapter) cluster() hub.ClusterID {
	return hub.ClusterID(a.client.Account)
}

// Start registers the connection, which closes the one it replaces, and then
// lets the cluster catch the hub up on what it missed.
func (a *Adapter) Start(ctx context.Context) error {
	closeConnection := utils.ConnectionCloserFromContext(ctx)
	if closeConnection == nil {
		closeConnection = func() {}
	}
	a.closeConnection = closeConnection
	a.paused.Store(false)
	if err := a.registry.Connect(ctx, a.cluster(), a.client.ConnectionId, closeConnection); err != nil {
		return err
	}
	// Only this pass catches the hub up after a reconnect, so without it the cluster must connect again.
	if err := a.reconcile(ctx); err != nil {
		return fmt.Errorf("reconcile at connect: %w", err)
	}
	passes, stop := context.WithCancel(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped {
		stop()
		return nil
	}
	a.stopPasses = stop
	go a.keepPassing(passes)
	return nil
}

// keepPassing sweeps once, then reconciles and sweeps each time the cluster's interval has passed
// since the last pass began, until the connection ends.
func (a *Adapter) keepPassing(ctx context.Context) {
	last := time.Now()
	a.sweep(ctx)
	recheck := cmp.Or(a.opts.RecheckInterval, time.Minute)
	interval := a.opts.PassInterval
	for ctx.Err() == nil {
		interval = a.passInterval(ctx, interval)
		if interval > 0 && !time.Now().Before(last.Add(interval)) {
			last = time.Now()
			_ = a.reconcile(ctx)
			a.sweep(ctx)
			continue
		}
		wait := recheck
		if interval > 0 {
			wait = min(wait, time.Until(last.Add(interval)))
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

// passInterval reads the cluster's interval from the registry. Without an answer it keeps current.
func (a *Adapter) passInterval(ctx context.Context, current time.Duration) time.Duration {
	cluster, err := a.registry.Get(ctx, a.cluster())
	if err != nil {
		if ctx.Err() == nil {
			logger.L().Warning("cannot read the reconciliation interval of a cluster", helpers.String("account", a.client.Account), helpers.Error(err))
		}
		return current
	}
	if cluster.PassInterval != nil {
		return *cluster.PassInterval
	}
	return a.opts.PassInterval
}

func (a *Adapter) sweep(ctx context.Context) {
	if a.opts.Sweep == nil {
		return
	}
	if err := a.opts.Sweep(ctx, a.cluster()); err != nil && ctx.Err() == nil {
		logger.L().Warning("cannot sweep the object store of a cluster", helpers.String("account", a.client.Account), helpers.Error(err))
	}
}

// reconcile sends the cluster, kind by kind, the objects the hub holds. The cluster answers with
// what changed or is gone, and announces what the hub lacks. A failed kind waits for the next round.
// The error joins the failures of the stores.
func (a *Adapter) reconcile(ctx context.Context) error {
	return a.reconcileKinds(ctx, false)
}

// reconcileKinds covers the kinds the hub holds objects of, config maps, and the kinds that the
// config map of the cluster's synchronizer names. With lackingOnly it skips the kinds the hub holds.
func (a *Adapter) reconcileKinds(ctx context.Context, lackingOnly bool) error {
	counts, err := a.ingester.Counts(ctx, a.cluster())
	if err != nil {
		logger.L().Warning("cannot reconcile a cluster", helpers.String("account", a.client.Account), helpers.Error(err))
		return err
	}
	kinds := map[hub.Kind]bool{configMaps: true}
	for kind := range counts {
		kinds[kind] = true
	}
	synced, failed := a.syncedKinds(ctx)
	for _, kind := range synced {
		kinds[kind] = true
	}
	sorted := slices.SortedFunc(maps.Keys(kinds), func(x, y hub.Kind) int { return cmp.Compare(x.String(), y.String()) })
	for _, kind := range sorted {
		if lackingOnly && counts[kind] > 0 {
			continue
		}
		if err := a.reconcileKind(ctx, kind); err != nil {
			logger.L().Warning("cannot reconcile a kind",
				helpers.String("account", a.client.Account), helpers.String("kind", kind.String()), helpers.Error(err))
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// syncedKinds returns the kinds that the cluster's synchronizer says it syncs, as far as the hub knows,
// and the failures of the stores. A list it cannot parse costs only the kinds it would name.
func (a *Adapter) syncedKinds(ctx context.Context) ([]hub.Kind, error) {
	metas, err := a.ingester.List(ctx, a.cluster(), configMaps)
	if err != nil {
		logger.L().Warning("cannot list the config maps of a cluster", helpers.String("account", a.client.Account), helpers.Error(err))
		return nil, err
	}
	var kinds []hub.Kind
	var failed error
	for _, meta := range metas {
		if meta.Key.Name != syncConfigName {
			continue
		}
		object, err := a.ingester.Get(ctx, meta.Key)
		// A lost blob is no outage: refusing the connection for it would refuse every connect.
		if err != nil && !errors.Is(err, hub.ErrNotFound) {
			failed = errors.Join(failed, err)
		} else if err == nil {
			var found []hub.Kind
			found, err = syncedKinds(object)
			kinds = append(kinds, found...)
		}
		if err != nil {
			logger.L().Warning("cannot read the kinds a cluster syncs",
				helpers.String("account", a.client.Account), helpers.String("namespace", meta.Key.Namespace), helpers.Error(err))
		}
	}
	return kinds, failed
}

func (a *Adapter) reconcileKind(ctx context.Context, kind hub.Kind) error {
	metas, err := a.ingester.List(ctx, a.cluster(), kind)
	if err != nil {
		return err
	}
	items := make([]domain.NewChecksum, len(metas))
	for i, meta := range metas {
		items[i] = domain.NewChecksum{
			Namespace:       meta.Key.Namespace,
			Name:            meta.Key.Name,
			ResourceVersion: domain.ToResourceVersion(meta.ResourceVersion),
		}
	}
	// The cluster rejects an empty list. With the placeholder it announces every object of the kind.
	if len(items) == 0 {
		items = []domain.NewChecksum{{Name: placeholderName}}
	}
	// A batch that cannot be sent is no failure of the stores, so it only waits for the next round.
	if err := a.callbacks.Batch(ctx, domain.Kind{Group: kind.Group, Version: kind.Version, Resource: kind.Resource},
		domain.ReconciliationBatch, domain.BatchItems{NewChecksum: items}); err != nil {
		logger.L().Warning("cannot send a reconciliation batch",
			helpers.String("account", a.client.Account), helpers.String("kind", kind.String()), helpers.Error(err))
	}
	return nil
}

// stored is called for every object the hub took in. With the config map of the cluster's
// synchronizer the hub learns which kinds to expect, and asks for those it holds nothing of.
func (a *Adapter) stored(ctx context.Context, key hub.ObjectKey) {
	if key.Kind == configMaps && key.Name == syncConfigName {
		_ = a.reconcileKinds(ctx, true)
	}
}

func (a *Adapter) Stop(ctx context.Context) error {
	a.mu.Lock()
	a.stopped = true
	if a.stopPasses != nil {
		a.stopPasses()
	}
	a.mu.Unlock()
	return a.registry.Disconnect(ctx, a.cluster(), a.client.ConnectionId)
}

func (a *Adapter) IsRelated(_ context.Context, id domain.ClientIdentifier) bool {
	return id.Account == a.client.Account && id.Cluster == a.client.Cluster
}

func (a *Adapter) key(id domain.KindName) (hub.ObjectKey, error) {
	if id.Kind == nil {
		return hub.ObjectKey{}, fmt.Errorf("%w: object %q has no kind", hub.ErrRefused, id.Name)
	}
	return hub.ObjectKey{
		Cluster:   a.cluster(),
		Kind:      hub.Kind{Group: id.Kind.Group, Version: id.Kind.Version, Resource: id.Kind.Resource},
		Namespace: id.Namespace,
		Name:      id.Name,
	}, nil
}

// failed pauses the stream when err is a failure of the stores: the hub closes the connection
// rather than drop the cluster's next messages, and the reconciliation of the next connect
// repairs what was lost. A refused message does not pause the stream.
func (a *Adapter) failed(ctx context.Context, key hub.ObjectKey, err error) error {
	if err == nil || errors.Is(err, hub.ErrRefused) || ctx.Err() != nil {
		return err
	}
	if a.paused.CompareAndSwap(false, true) {
		logger.L().Warning("a write failed in the stores: the hub closes the sync connection, the cluster reconnects when they work again",
			helpers.String("account", a.client.Account), helpers.String("kind", key.Kind.String()),
			helpers.String("namespace", key.Namespace), helpers.String("name", key.Name), helpers.Error(err))
		if a.closeConnection != nil {
			a.closeConnection()
		}
	}
	return err
}

// take returns the key of a message the adapter may take.
func (a *Adapter) take(id domain.KindName) (hub.ObjectKey, error) {
	if a.paused.Load() {
		return hub.ObjectKey{}, errPaused
	}
	return a.key(id)
}

func (a *Adapter) PutObject(ctx context.Context, id domain.KindName, _ string, object []byte) error {
	key, err := a.take(id)
	if err != nil {
		return err
	}
	if err := a.ingester.Put(ctx, key, object); err != nil {
		return a.failed(ctx, key, err)
	}
	a.stored(ctx, key)
	return nil
}

func (a *Adapter) DeleteObject(ctx context.Context, id domain.KindName) error {
	key, err := a.take(id)
	if err != nil {
		return err
	}
	return a.failed(ctx, key, a.ingester.Delete(ctx, key))
}

// VerifyObject asks the cluster for an object that the hub lacks or holds in another version.
func (a *Adapter) VerifyObject(ctx context.Context, id domain.KindName, checksum string) error {
	key, err := a.take(id)
	if err != nil {
		return err
	}
	meta, err := a.ingester.Stat(ctx, key)
	if err != nil && !errors.Is(err, hub.ErrNotFound) {
		return a.failed(ctx, key, err)
	}
	if err == nil && meta.Checksum == checksum {
		return nil
	}
	return a.callbacks.GetObject(ctx, id, emptyObject)
}

// PatchObject applies a change, and asks for the object when the result is not what the cluster has.
func (a *Adapter) PatchObject(ctx context.Context, id domain.KindName, checksum string, patch []byte) error {
	key, err := a.take(id)
	if err != nil {
		return err
	}
	err = a.ingester.Patch(ctx, key, checksum, patch)
	if errors.Is(err, hub.ErrChecksumMismatch) {
		return a.callbacks.GetObject(ctx, id, emptyObject)
	}
	if err != nil {
		return a.failed(ctx, key, err)
	}
	a.stored(ctx, key)
	return nil
}

func (a *Adapter) GetObject(context.Context, domain.KindName, []byte) error {
	return errors.New("the hub does not send objects to member clusters")
}

func (a *Adapter) Batch(context.Context, domain.Kind, domain.BatchType, domain.BatchItems) error {
	return errors.New("the hub does not accept batches")
}

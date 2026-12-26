package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	jsonpatch "github.com/evanphx/json-patch"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"github.com/kubescape/multi-cluster-hub/internal/server"
	storageutils "github.com/kubescape/storage/pkg/utils"
	"github.com/kubescape/synchronizer/core"
	"github.com/kubescape/synchronizer/domain"
)

const pingEvery = 50 * time.Second

type traffic struct {
	messages, bytes, changes atomic.Int64
	backlog                  atomic.Int64
}

type member struct {
	name, account, accessKey string
	shape                    shape
	traffic                  *traffic

	mu        sync.Mutex
	objects   map[string]*object
	list      []*object
	counter   int
	announced bool

	queue   chan func() []byte
	pending atomic.Int64
	msgID   atomic.Int64
}

func newMember(name, account, accessKey string, s shape, t *traffic) *member {
	m := &member{name: name, account: account, accessKey: accessKey, shape: s, traffic: t,
		objects: map[string]*object{}, list: s.objects(), queue: make(chan func() []byte, 1<<16)}
	for _, o := range m.list {
		m.objects[objectID(o.spec.kind, o.namespace, o.name)] = o
	}
	m.counter = len(m.list)
	return m
}

func objectID(kind domain.Kind, namespace, name string) string {
	return kind.String() + "/" + namespace + "/" + name
}

func (m *member) run(ctx context.Context, synchronizerURL string) error {
	for ctx.Err() == nil {
		err := m.connection(ctx, synchronizerURL)
		if ctx.Err() != nil {
			return nil
		}
		fmt.Printf("member %s: connection lost (%v), reconnecting\n", m.name, err)
		time.Sleep(time.Second)
	}
	return nil
}

func (m *member) connection(ctx context.Context, synchronizerURL string) error {
	headers := http.Header{
		core.AccountHeader: {m.account}, core.AccessKeyHeader: {m.accessKey}, core.ClusterNameHeader: {m.name},
		core.VersionHeader: {server.MinClientVersion},
	}
	conn, _, _, err := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}.Dial(ctx, synchronizerURL)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	go m.write(ctx, conn)
	go m.ping(ctx)
	// The client announces every object it holds when it starts, not when it reconnects.
	m.mu.Lock()
	if !m.announced {
		m.announced = true
		for _, o := range m.list {
			m.send(m.newChecksum(o))
		}
	}
	m.mu.Unlock()
	return m.read(ctx, conn)
}

func marshal(message any) []byte {
	data, err := json.Marshal(message)
	if err != nil {
		panic(err)
	}
	return data
}

// send queues, so that reading the hub goes on while the hub is slow to read.
func (m *member) send(message any) {
	data := marshal(message)
	m.enqueue(func() []byte { return data })
}

// sendLater builds at write time: queued whole objects would hold the fleet's data in memory.
func (m *member) sendLater(build func() any) {
	m.enqueue(func() []byte {
		m.mu.Lock()
		message := build()
		m.mu.Unlock()
		return marshal(message)
	})
}

func (m *member) enqueue(message func() []byte) {
	backlog := m.pending.Add(1)
	for {
		seen := m.traffic.backlog.Load()
		if backlog <= seen || m.traffic.backlog.CompareAndSwap(seen, backlog) {
			break
		}
	}
	m.queue <- message
}

func (m *member) write(ctx context.Context, conn net.Conn) {
	for {
		select {
		case <-ctx.Done():
			return
		case message := <-m.queue:
			data := message()
			m.pending.Add(-1)
			if err := wsutil.WriteClientBinary(conn, data); err != nil {
				conn.Close()
				return
			}
			m.traffic.messages.Add(1)
			m.traffic.bytes.Add(int64(len(data)))
		}
	}
}

func (m *member) ping(ctx context.Context) {
	event := domain.EventPing
	for {
		m.send(domain.Generic{Event: &event, MsgId: m.nextID()})
		select {
		case <-ctx.Done():
			return
		case <-time.After(pingEvery):
		}
	}
}

func (m *member) nextID() string {
	return fmt.Sprintf("%s-%d", m.account, m.msgID.Add(1))
}

func (m *member) read(ctx context.Context, conn net.Conn) error {
	for {
		data, err := wsutil.ReadServerBinary(conn)
		if err != nil {
			return err
		}
		var generic domain.Generic
		if err := json.Unmarshal(data, &generic); err != nil || generic.Event == nil {
			continue
		}
		switch *generic.Event {
		case domain.EventGetObject:
			var request domain.GetObject
			if err := json.Unmarshal(data, &request); err == nil && request.Kind != nil {
				m.answerGet(*request.Kind, request.Namespace, request.Name)
			}
		case domain.EventBatch:
			var batch domain.Batch
			if err := json.Unmarshal(data, &batch); err == nil && batch.Kind != nil && batch.Items != nil &&
				batch.BatchType == string(domain.ReconciliationBatch) {
				m.reconcile(*batch.Kind, batch.Items.NewChecksum)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (m *member) newChecksum(o *object) domain.NewChecksum {
	event := domain.EventNewChecksum
	kind := o.spec.kind
	return domain.NewChecksum{Event: &event, Kind: &kind, Namespace: o.namespace, Name: o.name, MsgId: m.nextID(), Depth: 1,
		ResourceVersion: o.resourceVersion, Checksum: checksum(m.shape.render(m.name, o))}
}

func checksum(object []byte) string {
	sum, err := storageutils.CanonicalHash(object)
	if err != nil {
		panic(err)
	}
	return sum
}

// answerGet sends a patched kind as a patch: the hub applies it to an empty base.
func (m *member) answerGet(kind domain.Kind, namespace, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[objectID(kind, namespace, name)]
	if !ok {
		event := domain.EventObjectDeleted
		m.send(domain.ObjectDeleted{Event: &event, Kind: &kind, Namespace: namespace, Name: name, MsgId: m.nextID(), Depth: 1})
		return
	}
	if o.spec.patch {
		m.sendLater(func() any {
			object := m.shape.render(m.name, o)
			event := domain.EventPatchObject
			return domain.PatchObject{Event: &event, Kind: &kind, Namespace: namespace, Name: name, MsgId: m.nextID(), Depth: 1,
				ResourceVersion: o.resourceVersion, Checksum: checksum(object), Patch: string(object)}
		})
		return
	}
	m.sendLater(func() any { return m.put(o, m.shape.render(m.name, o)) })
}

func (m *member) put(o *object, object []byte) domain.PutObject {
	event := domain.EventPutObject
	kind := o.spec.kind
	return domain.PutObject{Event: &event, Kind: &kind, Namespace: o.namespace, Name: o.name, MsgId: m.nextID(), Depth: 1,
		ResourceVersion: o.resourceVersion, Checksum: checksum(object), Object: string(object)}
}

// reconcile follows reconcileBatchProcessingFunc of the synchronizer's in-cluster client.
func (m *member) reconcile(kind domain.Kind, hubItems []domain.NewChecksum) {
	m.mu.Lock()
	defer m.mu.Unlock()
	held := map[string]domain.NewChecksum{}
	for _, item := range hubItems {
		held[objectID(kind, item.Namespace, item.Name)] = item
	}
	for id, item := range held {
		o, ok := m.objects[id]
		switch {
		case !ok:
			event := domain.EventObjectDeleted
			m.send(domain.ObjectDeleted{Event: &event, Kind: &kind, Namespace: item.Namespace, Name: item.Name, MsgId: m.nextID(), Depth: 1})
		case o.resourceVersion != item.ResourceVersion:
			m.sendLater(func() any { return m.put(o, m.shape.render(m.name, o)) })
		}
	}
	for _, o := range m.list {
		if o.spec.kind.String() == kind.String() {
			if _, ok := held[objectID(kind, o.namespace, o.name)]; !ok {
				m.send(m.newChecksum(o))
			}
		}
	}
}

func (m *member) change(random *rand.Rand, kubescapeShare float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var o *object
	for o == nil {
		candidate := m.list[random.IntN(len(m.list))]
		switch candidate.spec {
		case pods, replicaSets, deployments, daemonSets, statefulSets, nodes, jobs:
			if random.Float64() >= kubescapeShare {
				o = candidate
			}
		case vulnSummaries, scanSummaries:
			if random.Float64() < kubescapeShare {
				o = candidate
			}
		}
	}
	before := m.shape.render(m.name, o)
	m.counter++
	o.generation++
	o.resourceVersion = m.counter
	after := m.shape.render(m.name, o)
	m.traffic.changes.Add(1)
	if !o.spec.patch {
		m.send(m.put(o, after))
		return
	}
	patch, err := jsonpatch.CreateMergePatch(before, after)
	if err != nil {
		panic(err)
	}
	event := domain.EventPatchObject
	kind := o.spec.kind
	m.send(domain.PatchObject{Event: &event, Kind: &kind, Namespace: o.namespace, Name: o.name, MsgId: m.nextID(), Depth: 1,
		ResourceVersion: o.resourceVersion, Checksum: checksum(after), Patch: string(patch)})
}

func (m *member) size() (objects int, bytes int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.list {
		bytes += int64(len(m.shape.render(m.name, o)))
	}
	return len(m.list), bytes
}

func synchronizerURL(hubURL string) string {
	return "ws" + strings.TrimPrefix(hubURL, "http") + "/synchronizer"
}

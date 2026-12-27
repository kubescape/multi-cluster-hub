package ingest_test

import (
	"errors"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/ingest"
)

var secrets = hub.Kind{Version: "v1", Resource: "secrets"}

const (
	secret = `{"apiVersion":"v1","kind":"Secret","type":"Opaque",` +
		`"metadata":{"name":"db","namespace":"default","resourceVersion":"7","annotations":{"keep":"me",` +
		`"kubectl.kubernetes.io/last-applied-configuration":"{\"data\":{\"password\":\"aHVudGVyMg==\"}}"}},` +
		`"data":{"password":"aHVudGVyMg=="},"stringData":{"token":"plain-token"}}`
	redactedSecret = `{"apiVersion":"v1","kind":"Secret",` +
		`"metadata":{"annotations":{"keep":"me"},"name":"db","namespace":"default","resourceVersion":"7"},"type":"Opaque"}`
)

func TestRedact(t *testing.T) {
	tests := []struct {
		name   string
		kind   hub.Kind
		object string
		want   string
	}{
		{name: "secret", kind: secrets, object: secret, want: redactedSecret},
		{name: "secret without the annotation", kind: secrets,
			object: `{"metadata":{"name":"db","annotations":{"keep":"me"}},"data":{"k":"dg=="}}`,
			want:   `{"metadata":{"name":"db","annotations":{"keep":"me"}}}`},
		{name: "secret with null metadata", kind: secrets, object: `{"metadata":null,"data":{"k":"dg=="}}`, want: `{"metadata":null}`},
		{name: "merge patch of a secret", kind: secrets, object: `{"data":{"k":"dg=="}}`, want: `{}`},
		{name: "another kind", kind: pods, object: `{"data":{"k":"v"}, "x": 1}`, want: `{"data":{"k":"v"}, "x": 1}`},
		{name: "a secret in another group", kind: hub.Kind{Group: "example.com", Version: "v1", Resource: "secrets"},
			object: `{"data":{"k":"v"}}`, want: `{"data":{"k":"v"}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ingest.Redact(tt.kind, []byte(tt.object))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("Redact() = %s, want %s", got, tt.want)
			}
		})
	}
	for _, object := range []string{`not json`, `{"metadata":"text"}`, `{"metadata":{"annotations":"text"}}`} {
		if _, err := ingest.Redact(secrets, []byte(object)); err == nil {
			t.Errorf("Redact(%s) succeeded", object)
		}
	}
}

// The hub keeps a Secret without its values, under the checksum of the cluster's object.
func TestASecretIsStoredWithoutItsValues(t *testing.T) {
	blobs, index := realStores(t)
	ingester, ctx := newIngester(t, blobs, index), t.Context()
	key := hub.ObjectKey{Cluster: "a", Kind: secrets, Namespace: "default", Name: "db"}
	checksum, err := hubtest.Checksum([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	held := func(when string) {
		t.Helper()
		if got, err := ingester.Get(ctx, key); err != nil || string(got) != redactedSecret {
			t.Errorf("%s: Get() = %s, %v, want %s", when, got, err, redactedSecret)
		}
		if meta, err := ingester.Stat(ctx, key); err != nil || meta.Checksum != checksum || meta.ResourceVersion != "7" {
			t.Errorf("%s: Stat() = %+v, %v, want the checksum of the cluster's object at resource version 7", when, meta, err)
		}
	}

	if err := ingester.Put(ctx, key, []byte(secret)); err != nil {
		t.Fatal(err)
	}
	held("after a put")

	changed, err := hubtest.Checksum([]byte(`{"changed":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := ingester.Patch(ctx, key, changed, []byte(`{"data":{"password":"bmV3"}}`)); !errors.Is(err, hub.ErrChecksumMismatch) {
		t.Errorf("Patch() of a held secret = %v, want ErrChecksumMismatch", err)
	}
	held("after a patch")

	// A patch that is the whole object is stored as a put.
	if err := ingester.Patch(ctx, key, checksum, []byte(secret)); err != nil {
		t.Fatal(err)
	}
	held("after a patch that is the object")
}

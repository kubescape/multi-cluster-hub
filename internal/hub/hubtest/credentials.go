package hubtest

import (
	"errors"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func CredentialStore(t *testing.T, newStore func(t *testing.T) hub.CredentialStore) {
	unauthorized := func(t *testing.T, store hub.CredentialStore, cluster hub.ClusterID, accessKey, when string) {
		t.Helper()
		if err := store.Verify(t.Context(), cluster, accessKey); !errors.Is(err, hub.ErrUnauthorized) {
			t.Errorf("Verify() %s error = %v, want ErrUnauthorized", when, err)
		}
	}

	t.Run("verify accepts only the cluster's key", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		keyA, err := store.Issue(ctx, "a")
		noError(t, err)
		keyB, err := store.Issue(ctx, "b")
		noError(t, err)
		if keyA == "" || keyA == keyB {
			t.Fatalf("Issue() returned keys %q and %q", keyA, keyB)
		}

		noError(t, store.Verify(ctx, "a", keyA))
		unauthorized(t, store, "a", keyB, "with another cluster's key")
		unauthorized(t, store, "a", "", "with an empty key")
		unauthorized(t, store, "unknown", keyA, "for an unknown cluster")
	})

	t.Run("issue replaces the key", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		first, err := store.Issue(ctx, "a")
		noError(t, err)
		second, err := store.Issue(ctx, "a")
		noError(t, err)

		noError(t, store.Verify(ctx, "a", second))
		unauthorized(t, store, "a", first, "with the replaced key")
	})

	t.Run("revoke", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		accessKey, err := store.Issue(ctx, "a")
		noError(t, err)

		noError(t, store.Revoke(ctx, "a"))
		unauthorized(t, store, "a", accessKey, "after revoke")
		noError(t, store.Revoke(ctx, "a"))
		noError(t, store.Revoke(ctx, "unknown"))
	})
}

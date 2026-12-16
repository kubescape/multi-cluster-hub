package hubtest

import (
	"errors"
	"reflect"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func FrameworkStore(t *testing.T, newStore func(t *testing.T) hub.FrameworkStore) {
	baseline := hub.Framework{Name: "Our Baseline", Description: "what we check", ControlIDs: []string{"C-0002", "C-0001", "X-1"}}
	stored := baseline
	stored.Custom = true

	t.Run("create, get, and list", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		if list, err := store.List(ctx); err != nil || len(list) != 0 {
			t.Fatalf("List() of an empty store = %+v, %v; want none", list, err)
		}
		noError(t, store.Create(ctx, baseline))
		noError(t, store.Create(ctx, hub.Framework{Name: "a-team", ControlIDs: []string{"C-0001"}}))
		noError(t, store.Create(ctx, hub.Framework{Name: "Zeta", ControlIDs: []string{"C-0003"}}))

		for _, name := range []string{"Our Baseline", "our baseline", "OUR BASELINE"} {
			got, err := store.Get(ctx, name)
			if err != nil || !reflect.DeepEqual(got, stored) {
				t.Errorf("Get(%q) = %+v, %v; want %+v", name, got, err, stored)
			}
		}
		if _, err := store.Get(ctx, "missing"); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() of a missing framework error = %v, want ErrNotFound", err)
		}
		list, err := store.List(ctx)
		noError(t, err)
		var names []string
		for _, framework := range list {
			names = append(names, framework.Name)
		}
		if want := []string{"Our Baseline", "Zeta", "a-team"}; !reflect.DeepEqual(names, want) || !reflect.DeepEqual(list[0], stored) {
			t.Errorf("List() = %+v; want %v, the first one %+v", list, want, stored)
		}
	})

	t.Run("a name is taken in any case", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		noError(t, store.Create(ctx, baseline))
		if err := store.Create(ctx, hub.Framework{Name: "OUR baseline", ControlIDs: []string{"C-0009"}}); !errors.Is(err, hub.ErrAlreadyExists) {
			t.Errorf("Create() of a taken name error = %v, want ErrAlreadyExists", err)
		}
		got, err := store.Get(ctx, baseline.Name)
		if err != nil || !reflect.DeepEqual(got, stored) {
			t.Errorf("Get() after the refused create = %+v, %v; want %+v", got, err, stored)
		}
	})

	t.Run("replace keeps the name", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		noError(t, store.Create(ctx, baseline))
		noError(t, store.Replace(ctx, hub.Framework{Name: "our BASELINE", ControlIDs: []string{"C-0005"}}))
		want := hub.Framework{Name: "Our Baseline", ControlIDs: []string{"C-0005"}, Custom: true}
		got, err := store.Get(ctx, "Our Baseline")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Get() after Replace() = %+v, %v; want %+v", got, err, want)
		}
		if err := store.Replace(ctx, hub.Framework{Name: "missing", ControlIDs: []string{"C-0001"}}); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Replace() of a missing framework error = %v, want ErrNotFound", err)
		}
	})

	t.Run("delete", func(t *testing.T) {
		store, ctx := newStore(t), t.Context()
		noError(t, store.Create(ctx, baseline))
		noError(t, store.Delete(ctx, "OUR BASELINE"))
		if _, err := store.Get(ctx, baseline.Name); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("Get() after Delete() error = %v, want ErrNotFound", err)
		}
		if err := store.Delete(ctx, baseline.Name); !errors.Is(err, hub.ErrNotFound) {
			t.Errorf("a second Delete() error = %v, want ErrNotFound", err)
		}
		noError(t, store.Create(ctx, baseline))
	})
}

package hubtest

import (
	"reflect"
	"slices"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// Extractor runs the contract tests with a valid object of the extractor's kind.
func Extractor(t *testing.T, extractor hub.Extractor, valid []byte) {
	kind := extractor.Kind()
	k := key("a", kind, "default", "web")

	t.Run("kind", func(t *testing.T) {
		if kind.Version == "" || kind.Resource == "" {
			t.Errorf("Kind() = %+v, want a version and a resource", kind)
		}
	})

	t.Run("extract is repeatable and leaves the object alone", func(t *testing.T) {
		input := slices.Clone(valid)
		first, err := extractor.Extract(k, input)
		noError(t, err)
		second, err := extractor.Extract(k, input)
		noError(t, err)
		if !reflect.DeepEqual(first, second) {
			t.Errorf("Extract() = %v, then %v", first, second)
		}
		if !slices.Equal(input, valid) {
			t.Error("Extract() changed the object")
		}
		for _, row := range first {
			if row.Table == "" {
				t.Errorf("Extract() returned a row without a table: %v", row)
			}
		}
	})

	t.Run("extract rejects an object that is not JSON", func(t *testing.T) {
		if _, err := extractor.Extract(k, []byte("not json")); err == nil {
			t.Error("Extract() error = nil")
		}
	})
}

package sqlstore

import (
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
)

func TestFrameworkStore(t *testing.T) {
	hubtest.FrameworkStore(t, func(t *testing.T) hub.FrameworkStore {
		return NewFrameworkStore(openMigrated(t))
	})
}

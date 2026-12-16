package sqlstore_test

import (
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

func TestFrameworkStore(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		hubtest.FrameworkStore(t, func(t *testing.T) hub.FrameworkStore {
			return sqlstore.NewFrameworkStore(sqlstoretest.Migrated(t, kind))
		})
	})
}

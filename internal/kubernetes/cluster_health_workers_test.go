// cluster_health_workers_test.go — coverage for the defensive maxWorkers<=0
// fallback in validateAllClusters (a worker-pool guard). The base
// suite always passes a positive worker count, leaving the `maxWorkers <= 0 →
// 20` fallback line uncovered.
package kubernetes

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestValidateAllClusters_ZeroWorkersFallback verifies the defensive fallback:
// validateAllClusters called with maxWorkers <= 0 still validates every cluster
// (the pool size falls back to 20 internally) rather than dividing by zero or
// dispatching nothing.
func TestValidateAllClusters_ZeroWorkersFallback(t *testing.T) {
	clusters := map[string]*Cluster{
		"c1": mockCluster("c1", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"c2": mockCluster("c2", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	}
	cm := createTestClusterManager(t, clusters)
	// Disable arm (HardTimeout left 0) keeps this focused on the worker-count
	// fallback, not the wrapper.
	rec := newRecordingValidator()
	cm.validateClusterFn = rec.fn

	cm.validateAllClusters(context.Background(), 0, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC) // 0 → fallback to 20

	assert.True(t, rec.validated("c1"), "c1 must be validated despite maxWorkers=0 (fallback)")
	assert.True(t, rec.validated("c2"), "c2 must be validated despite maxWorkers=0 (fallback)")
}

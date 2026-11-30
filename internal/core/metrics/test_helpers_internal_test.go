// test_helpers_internal_test.go contains helpers used only by metrics package tests.
package metrics

import (
	"k8s.io/client-go/dynamic/fake"

	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func newTestInformerPoolWithCluster(dynamicClient *fake.FakeDynamicClient, logger *logpkg.Logger) (*informer.InformerPool, *kubernetes.ClusterManager) {
	clusterManager := newTestClusterManager()
	pool := informer.NewInformerPool(nil, clusterManager, logger)
	pool.SetDynamicClientForTesting("test-cluster", dynamicClient)
	return pool, clusterManager
}

// Package metrics - test_helpers.go
//
// Helper functions for unit and integration tests of MetricsAggregator.
// They give tests a convenient API to the internal structures of the
// aggregator without direct access to private fields.
//
// Note: this file is in the main metrics package but is used
// only in tests. Methods are named with a "Test" marker to make their purpose explicit.
package metrics

import (
	"fmt"
	"time"

	"k8s.io/client-go/rest"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// setTestNodeSpecMetrics - helper that sets spec metrics in tests
//
// Used in unit tests to set spec metrics directly without triggering
// event handlers. Safe for concurrent use.
//
// Parameters:
// - nodeName: node name
// - spec: spec metrics to set
//
// Thread-safe: uses specMutex
func (a *MetricsAggregator) setTestNodeSpecMetrics(nodeName string, spec *NodeSpecMetrics) {
	a.specMutex.Lock()
	defer a.specMutex.Unlock()
	a.nodeSpecCache[nodeName] = spec
}

// setTestNodeUsageMetrics - helper that sets usage metrics in tests
//
// Used in unit tests to set usage metrics directly without triggering
// metrics polling. Safe for concurrent use.
//
// Parameters:
// - nodeName: node name
// - usage: usage metrics to set
//
// Thread-safe: uses usageMutex
func (a *MetricsAggregator) setTestNodeUsageMetrics(nodeName string, usage *NodeUsageMetrics) {
	a.usageMutex.Lock()
	defer a.usageMutex.Unlock()
	a.nodeUsageCache[nodeName] = usage
}

// setTestAggregatedMetrics - helper that sets full metrics in tests
//
// A convenient helper that sets both the spec and the usage parts of the metrics.
// Splits AggregatedNodeMetrics into spec and usage components.
//
// Parameters:
// - nodeName: node name
// - metrics: full metrics to set
//
// Thread-safe: uses both mutexes
func (a *MetricsAggregator) setTestAggregatedMetrics(nodeName string, metrics *AggregatedNodeMetrics) {
	// Build the spec part
	spec := &NodeSpecMetrics{
		NodeName:        nodeName,
		LastUpdated:     metrics.LastUpdated,
		Requests:        metrics.Requests,
		Limits:          metrics.Limits,
		Allocatable:     metrics.Allocatable,
		PodCountCurrent: metrics.PodCountCurrent,
		CPUCapacity:     metrics.CPUCapacity,
		MemoryCapacity:  metrics.MemoryCapacity,
		PodsCapacity:    metrics.PodsCapacity,
	}

	// Build the usage part (only if non-zero OR there is a node-level sample)
	var usage *NodeUsageMetrics
	if !metrics.CPUUsageTotal.IsZero() || !metrics.MemoryUsageTotal.IsZero() || metrics.HasNodeUsage {
		usage = &NodeUsageMetrics{
			NodeName:         nodeName,
			LastUpdated:      metrics.LastUpdated,
			CPUUsageTotal:    metrics.CPUUsageTotal,
			MemoryUsageTotal: metrics.MemoryUsageTotal,
			CPUUsageNode:     metrics.CPUUsageNode,
			MemoryUsageNode:  metrics.MemoryUsageNode,
			HasNodeUsage:     metrics.HasNodeUsage,
		}
	}

	// Set into the cache
	a.setTestNodeSpecMetrics(nodeName, spec)
	if usage != nil {
		a.setTestNodeUsageMetrics(nodeName, usage)
	}
}

// setTestPollerEntry - helper that sets pollerEntry in tests
//
// Used in unit tests to set a mock pollerEntry without running the
// real lifecycle (Start). Allows testing Subscribe and other
// methods that check for a pollerEntry.
//
// Parameters:
// - entry: PollerEntry to set (can be a minimal mock)
//
// Usage example:
//
//	entry := newTestPollerEntry("test-cluster")
//	aggregator.setTestPollerEntry(entry)
func (a *MetricsAggregator) setTestPollerEntry(entry *PollerEntry) {
	a.pollerEntry = entry
}

// newTestPollerEntry creates a minimal PollerEntry for unit tests
//
// Creates a PollerEntry with poller=nil, which means:
// - IsInError() returns (false, nil) - no error
// - Tests can check Subscribe without real metrics polling
//
// Parameters:
// - clusterID: cluster identifier
//
// Returns:
// - *PollerEntry: a minimal mock entry
func newTestPollerEntry(clusterID string) *PollerEntry {
	return &PollerEntry{
		clusterID:        clusterID,
		podMetricsCache:  make(map[string]*metricsv1beta1.PodMetrics),
		nodeMetricsCache: make(map[string]*metricsv1beta1.NodeMetrics),
		callbacks:        make(map[string]MetricsUpdateCallback),
	}
}

// ============================================================================
// ClusterNodes API test helpers (WatchClusterNodes)
// ============================================================================

// setTestStarted - helper that sets the started state in tests
//
// Used in unit tests to bypass the IsStarted() check in SubscribeClusterNodes
// and other methods without running the real lifecycle.
//
// Thread-safe: uses atomic.Bool
func (a *MetricsAggregator) setTestStarted(started bool) {
	a.started.Store(started)
}

// Helper functions for creating test data

// newTestClusterManager creates a mock ClusterManager for unit tests
//
// Creates a minimal ClusterManager with an empty configuration.
// Suitable for tests that do not need real access to a cluster.
//
// Returns:
// - *kubernetes.ClusterManager: mock cluster manager
func newTestClusterManager() *kubernetes.ClusterManager {
	// Build a minimal rest.Config for tests
	restConfig := &rest.Config{
		Host: "https://localhost:6443", // Fake address
	}

	// Use the constructor with a custom rest.Config
	clusterManager, err := kubernetes.NewClusterManagerWithConfig(restConfig, "test-cluster")
	if err != nil {
		// In tests this is a CRITICAL error
		panic(fmt.Sprintf("failed to create test cluster manager: %v", err))
	}

	return clusterManager
}

// ============================================================================
// EXPORTED TEST HELPERS (for cross-package tests, e.g. subscription package)
// ============================================================================

// NewTestAggregator creates a minimal MetricsAggregator for cross-package tests.
// Aggregator is marked as started with a mock poller entry.
// Used by NodeMetricsEnricher tests in the subscription package.
func NewTestAggregator(clusterName string, logger *logpkg.Logger) (*MetricsAggregator, error) {
	clusterManager := newTestClusterManager()
	informerPool := informer.NewInformerPool(nil, clusterManager, logger)
	pollerPool := NewMetricsPollerPool(nil, logger)
	config := DefaultMetricsAggregatorConfig(clusterName)

	agg, err := NewMetricsAggregator(config, informerPool, clusterManager, pollerPool, logger)
	if err != nil {
		return nil, err
	}

	agg.setTestPollerEntry(newTestPollerEntry(clusterName))
	agg.setTestStarted(true)

	return agg, nil
}

// NewTestManagedAggregator creates a ManagedAggregator for use in cross-package tests.
// The aggregator is marked as already started (startDone closed).
// Used by NodeMetricsEnricher tests in the subscription package.
func NewTestManagedAggregator(aggregator *MetricsAggregator) *ManagedAggregator {
	done := make(chan struct{})
	close(done)
	return &ManagedAggregator{
		aggregator:  aggregator,
		clusterName: aggregator.config.ClusterName,
		startDone:   done,
	}
}

// SetTestAggregatedMetrics is the exported version of setTestAggregatedMetrics for cross-package tests.
func (a *MetricsAggregator) SetTestAggregatedMetrics(nodeName string, m *AggregatedNodeMetrics) {
	a.setTestAggregatedMetrics(nodeName, m)
}

// ============================================================================
// EXPORTED TEST HELPERS: NamespaceMetricsAggregator (for subscription package tests)
// ============================================================================

// NewTestNamespaceAggregator creates a minimal NamespaceMetricsAggregator for cross-package tests.
// The aggregator is marked as started (no real informer/poller).
// Used by NamespaceMetricsEnricher tests in the subscription package.
func NewTestNamespaceAggregator(clusterName string, logger *logpkg.Logger) *NamespaceMetricsAggregator {
	clusterManager := newTestClusterManager()
	informerPool := informer.NewInformerPool(nil, clusterManager, logger)
	pollerPool := NewMetricsPollerPool(nil, logger)

	agg, err := NewNamespaceMetricsAggregator(&NamespaceMetricsAggregatorConfig{
		ClusterName:      clusterName,
		DebounceInterval: 1 * time.Millisecond,
	}, informerPool, clusterManager, pollerPool, logger)
	if err != nil {
		panic(fmt.Sprintf("failed to create test namespace aggregator: %v", err))
	}

	agg.started.Store(true)
	agg.setState(AggregatorStateRunning)
	return agg
}

// NewTestManagedNamespaceAggregator creates a ManagedNamespaceAggregator for cross-package tests.
// The aggregator is marked as already started (startDone closed).
func NewTestManagedNamespaceAggregator(aggregator *NamespaceMetricsAggregator) *ManagedNamespaceAggregator {
	done := make(chan struct{})
	close(done)
	return &ManagedNamespaceAggregator{
		aggregator:  aggregator,
		clusterName: aggregator.config.ClusterName,
		startDone:   done,
	}
}

// SetTestNamespaceSpecMetrics sets namespace spec metrics for cross-package tests.
func (a *NamespaceMetricsAggregator) SetTestNamespaceSpecMetrics(namespace string, spec *NamespaceSpecMetrics) {
	a.specMutex.Lock()
	a.namespaceSpecCache[namespace] = spec
	a.specMutex.Unlock()
}

// SetTestNamespaceUsageMetrics sets namespace usage metrics for cross-package tests.
func (a *NamespaceMetricsAggregator) SetTestNamespaceUsageMetrics(namespace string, usage *NamespaceUsageMetrics) {
	a.usageMutex.Lock()
	a.namespaceUsageCache[namespace] = usage
	a.usageMutex.Unlock()
}

// ============================================================================
// EXPORTED TEST HELPERS: WorkloadMetricsAggregator (for subscription package tests)
// ============================================================================

// NewTestWorkloadAggregator creates a minimal WorkloadMetricsAggregator for cross-package tests.
// The aggregator is marked as started (no real informer/poller).
// Used by WorkloadMetricsEnricher tests in the subscription package.
func NewTestWorkloadAggregator(clusterName string, logger *logpkg.Logger) *WorkloadMetricsAggregator {
	clusterManager := newTestClusterManager()
	informerPool := informer.NewInformerPool(nil, clusterManager, logger)
	pollerPool := NewMetricsPollerPool(nil, logger)

	agg, err := NewWorkloadMetricsAggregator(&WorkloadMetricsAggregatorConfig{
		ClusterName:      clusterName,
		DebounceInterval: 1 * time.Millisecond,
	}, informerPool, clusterManager, pollerPool, logger)
	if err != nil {
		panic(fmt.Sprintf("failed to create test workload aggregator: %v", err))
	}

	agg.started.Store(true)
	agg.setState(AggregatorStateRunning)
	return agg
}

// NewTestManagedWorkloadAggregator creates a ManagedWorkloadAggregator for cross-package tests.
// The aggregator is marked as already started (startDone closed).
func NewTestManagedWorkloadAggregator(aggregator *WorkloadMetricsAggregator) *ManagedWorkloadAggregator {
	done := make(chan struct{})
	close(done)
	return &ManagedWorkloadAggregator{
		aggregator:  aggregator,
		clusterName: aggregator.config.ClusterName,
		startDone:   done,
	}
}

// SetTestWorkloadSpecMetrics sets workload spec metrics for cross-package tests.
func (a *WorkloadMetricsAggregator) SetTestWorkloadSpecMetrics(workloadKey string, spec *WorkloadSpecMetrics) {
	a.specMutex.Lock()
	a.workloadSpecCache[workloadKey] = spec
	a.specMutex.Unlock()
}

// SetTestWorkloadUsageMetrics sets workload usage metrics for cross-package tests.
func (a *WorkloadMetricsAggregator) SetTestWorkloadUsageMetrics(workloadKey string, usage *WorkloadUsageMetrics) {
	a.usageMutex.Lock()
	a.workloadUsageCache[workloadKey] = usage
	a.usageMutex.Unlock()
}

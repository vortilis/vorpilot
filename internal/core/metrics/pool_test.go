// Package metrics - pool_test.go
//
// Unit tests for MetricsAggregatorPool focused on invalidation callbacks.
//
// Components under test:
// - Callback registration/unregistration API
// - ClusterManager integration
//
// NOTE: Full integration tests of the callback lifecycle belong in an
// integration test of the OnInvalidation() logic in the aggregator.
package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestCallbackRegistrationAPI checks that the callback API works
func TestCallbackRegistrationAPI(t *testing.T) {
	clusterManager := newTestClusterManager()
	clusterName := "test-cluster"

	// Check that a callback can be registered
	callbackInvoked := false
	clusterManager.RegisterInvalidationCallback(clusterName, "test_component", func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		callbackInvoked = true
		assert.Equal(t, pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, changeType)
		assert.Equal(t, "test reason", reason)
	})

	// Check that a callback can be unregistered (must not panic)
	clusterManager.UnregisterInvalidationCallback(clusterName, "test_component")

	// Check that unregistering a non-existent callback does not panic
	clusterManager.UnregisterInvalidationCallback("non-existent-cluster", "test_component")

	// The callback was not called in this test (only the API is checked)
	_ = callbackInvoked
}

// TestCallbackReplacementAPI checks callback replacement
func TestCallbackReplacementAPI(t *testing.T) {
	clusterManager := newTestClusterManager()
	clusterName := "test-cluster"

	// Register the first callback
	callback1Called := false
	clusterManager.RegisterInvalidationCallback(clusterName, "test_component", func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		callback1Called = true
	})

	// Register a second callback with the same ID (replaces the first)
	callback2Called := false
	clusterManager.RegisterInvalidationCallback(clusterName, "test_component", func(changeType pbv1.ClusterUpdate_ChangeType, reason string) {
		callback2Called = true
	})

	// Unregister
	clusterManager.UnregisterInvalidationCallback(clusterName, "test_component")

	// This smoke test only checks that the API does not panic
	_ = callback1Called
	_ = callback2Called
}

// TestOnInvalidationStub checks that the OnInvalidation stub exists and can be called
func TestOnInvalidationStub(t *testing.T) {
	// Create the aggregator config
	config := DefaultMetricsAggregatorConfig("test-cluster")

	// Create the aggregator WITHOUT starting it (to avoid nil pointer problems)
	logger := newTestLogger(t)
	clusterManager := newTestClusterManager()
	informerPool := newTestInformerPool(t)
	pollerPool := newTestPollerPool(t)

	aggregator, err := NewMetricsAggregator(config, informerPool, clusterManager, pollerPool, logger)
	assert.NoError(t, err)
	assert.NotNil(t, aggregator)

	// Call the OnInvalidation stub (must only log, not panic)
	aggregator.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_METADATA, "test reason")
	aggregator.OnInvalidation(pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, "server changed")

	// Test passed - the OnInvalidation stub works
}

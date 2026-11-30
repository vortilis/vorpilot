// Package metrics - aggregator_test.go
//
// Unit tests for MetricsAggregator using mock objects.
//
// Components under test:
// - NewMetricsAggregator: parameter validation
// - RefCount: increment/decrement operations
// - GetMetrics: reading metrics
// - InvalidateUsageCache: clearing the usage cache
// - ClassifyError: error classification (7 tests)
package metrics

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestNewMetricsAggregator tests aggregator creation with parameter validation
func TestNewMetricsAggregator(t *testing.T) {
	logger := newTestLogger(t)
	pool := newTestInformerPool(t)

	tests := []struct {
		name        string
		config      *MetricsAggregatorConfig
		pool        *informer.InformerPool
		logger      *logpkg.Logger
		expectError bool
		errorMsg    string
	}{
		{
			name:        "valid config",
			config:      DefaultMetricsAggregatorConfig("test-cluster"),
			pool:        pool,
			logger:      logger,
			expectError: false,
		},
		{
			name:        "nil config",
			config:      nil,
			pool:        pool,
			logger:      logger,
			expectError: true,
			errorMsg:    "config is required",
		},
		{
			name:        "nil pool",
			config:      DefaultMetricsAggregatorConfig("test-cluster"),
			pool:        nil,
			logger:      logger,
			expectError: true,
			errorMsg:    "informerPool is required",
		},
		{
			name:        "nil logger",
			config:      DefaultMetricsAggregatorConfig("test-cluster"),
			pool:        pool,
			logger:      nil,
			expectError: true,
			errorMsg:    "logger is required",
		},
		{
			name: "metrics server disabled",
			config: &MetricsAggregatorConfig{
				ClusterName:         "test-cluster",
				EnableMetricsServer: false,
				UpdateBufferSize:    100,
			},
			pool:        pool,
			logger:      logger,
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			aggregator, err := NewMetricsAggregator(tt.config, tt.pool, newTestClusterManager(), newTestPollerPool(t), tt.logger)

			if tt.expectError {
				assert.Error(t, err)
				assert.Nil(t, aggregator)
				if tt.errorMsg != "" {
					assert.Contains(t, err.Error(), tt.errorMsg)
				}
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, aggregator)
				assert.Equal(t, int32(1), aggregator.GetRefCount())
				assert.Equal(t, tt.config.ClusterName, aggregator.GetClusterName())
				assert.False(t, aggregator.IsStarted())
			}
		})
	}
}

// TestMetricsAggregator_RefCount tests the atomic refCount operations
func TestMetricsAggregator_RefCount(t *testing.T) {
	logger := newTestLogger(t)
	pool := newTestInformerPool(t)
	config := DefaultMetricsAggregatorConfig("test-cluster")

	aggregator, err := NewMetricsAggregator(config, pool, newTestClusterManager(), newTestPollerPool(t), logger)
	require.NoError(t, err)

	tests := []struct {
		name           string
		operation      func() int32
		expectedResult int32
	}{
		{
			name: "initial refCount",
			operation: func() int32 {
				return aggregator.GetRefCount()
			},
			expectedResult: 1,
		},
		{
			name: "increment refCount",
			operation: func() int32 {
				return aggregator.IncrementRefCount()
			},
			expectedResult: 2,
		},
		{
			name: "decrement refCount",
			operation: func() int32 {
				return aggregator.DecrementRefCount()
			},
			expectedResult: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.operation()
			assert.Equal(t, tt.expectedResult, result)
		})
	}
}

// TestMetricsAggregator_GetMetricsForNode tests reading metrics for a node
func TestMetricsAggregator_GetMetricsForNode(t *testing.T) {
	logger := newTestLogger(t)
	pool := newTestInformerPool(t)
	config := DefaultMetricsAggregatorConfig("test-cluster")

	aggregator, err := NewMetricsAggregator(config, pool, newTestClusterManager(), newTestPollerPool(t), logger)
	require.NoError(t, err)

	// Add metrics to the cache via a helper
	testMetrics := &AggregatedNodeMetrics{
		NodeName:    "node-1",
		LastUpdated: time.Now(),
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
		PodCountCurrent: 5,
	}

	aggregator.setTestAggregatedMetrics("node-1", testMetrics)

	tests := []struct {
		name         string
		nodeName     string
		expectExists bool
		expectedCPU  string
	}{
		{
			name:         "existing node",
			nodeName:     "node-1",
			expectExists: true,
			expectedCPU:  "2",
		},
		{
			name:         "non-existing node",
			nodeName:     "node-2",
			expectExists: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			metrics, exists := aggregator.GetMetricsForNode(tt.nodeName)

			assert.Equal(t, tt.expectExists, exists)

			if tt.expectExists {
				assert.NotNil(t, metrics)
				assert.Equal(t, tt.nodeName, metrics.NodeName)
				assert.Equal(t, tt.expectedCPU, metrics.Requests.Cpu().String())

				// Check that a copy was returned
				assert.NotSame(t, testMetrics, metrics, "GetMetricsForNode should return a copy")
			} else {
				assert.Nil(t, metrics)
			}
		})
	}
}

// TestMetricsAggregator_GetAllMetrics tests reading all metrics
func TestMetricsAggregator_GetAllMetrics(t *testing.T) {
	logger := newTestLogger(t)
	pool := newTestInformerPool(t)
	config := DefaultMetricsAggregatorConfig("test-cluster")

	aggregator, err := NewMetricsAggregator(config, pool, newTestClusterManager(), newTestPollerPool(t), logger)
	require.NoError(t, err)

	// Add several metrics via a helper
	aggregator.setTestAggregatedMetrics("node-1", &AggregatedNodeMetrics{
		NodeName: "node-1",
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
	})
	aggregator.setTestAggregatedMetrics("node-2", &AggregatedNodeMetrics{
		NodeName: "node-2",
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4")},
	})

	allMetrics := aggregator.GetAllMetrics()

	assert.Len(t, allMetrics, 2)
	assert.Contains(t, allMetrics, "node-1")
	assert.Contains(t, allMetrics, "node-2")
	assert.Equal(t, "2", allMetrics["node-1"].Requests.Cpu().String())
	assert.Equal(t, "4", allMetrics["node-2"].Requests.Cpu().String())
}

// newTestLogger creates a logger for unit tests
func newTestLogger(t *testing.T) *logpkg.Logger {
	config := logpkg.DefaultConfig()
	config.Level = logpkg.LevelDebug
	logger, err := logpkg.New(config)
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	return logger
}

// newTestInformerPool creates an InformerPool for unit tests
// ClusterManager = nil is fine for tests that do not call GetOrCreate
func newTestInformerPool(t *testing.T) *informer.InformerPool {
	logger := newTestLogger(t)
	// Create the pool without a ClusterManager (nil is fine for unit tests)
	pool := informer.NewInformerPool(nil, nil, logger)
	return pool
}

// newTestPollerPool creates a MetricsPollerPool for unit tests
func newTestPollerPool(t *testing.T) *MetricsPollerPool {
	logger := newTestLogger(t)
	pool := NewMetricsPollerPool(nil, logger)
	return pool
}

// ============================================================================
// Resilience: Tests for Error Classification
// ============================================================================

// TestMetricsAggregator_ClassifyError_MetricsServerUnavailable checks classification of metrics-server unavailable
func TestMetricsAggregator_ClassifyError_MetricsServerUnavailable(t *testing.T) {
	// Arrange
	aggregator := &MetricsAggregator{}

	testCases := []struct {
		name  string
		error string
	}{
		{"connection refused", "dial tcp 10.96.0.1:443: connect: connection refused"},
		{"timeout", "context deadline exceeded: timeout waiting for metrics-server"},
		{"no such host", "lookup metrics-server.kube-system.svc.cluster.local: no such host"},
		{"metrics-server explicit", "failed to reach metrics-server"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			err := &testErr{message: tc.error}
			code := aggregator.classifyError(err)

			// Assert
			if code != ErrorCodeMetricsServerUnavailable {
				t.Errorf("Expected ErrorCodeMetricsServerUnavailable, got %d", code)
			}
		})
	}
}

// TestMetricsAggregator_ClassifyError_MetricsAPIError checks classification of a metrics API error
func TestMetricsAggregator_ClassifyError_MetricsAPIError(t *testing.T) {
	// Arrange
	aggregator := &MetricsAggregator{}

	testCases := []struct {
		name  string
		error string
	}{
		{"503", "metrics API returned 503 Service Unavailable"},
		{"internal server error", "internal server error from metrics-server"},
		{"service unavailable", "service unavailable: metrics collection failed"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			err := &testErr{message: tc.error}
			code := aggregator.classifyError(err)

			// Assert
			if code != ErrorCodeMetricsAPIError {
				t.Errorf("Expected ErrorCodeMetricsAPIError, got %d", code)
			}
		})
	}
}

// TestMetricsAggregator_ClassifyError_ClusterUnavailable checks classification of cluster unavailable
func TestMetricsAggregator_ClassifyError_ClusterUnavailable(t *testing.T) {
	// Arrange
	aggregator := &MetricsAggregator{}

	testCases := []struct {
		name  string
		error string
	}{
		{"network issue", "network error connecting to cluster"},
		{"cluster down", "cluster is unreachable"},
		{"unreachable", "host unreachable: no route to host"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			err := &testErr{message: tc.error}
			code := aggregator.classifyError(err)

			// Assert
			if code != ErrorCodeClusterUnavailable {
				t.Errorf("Expected ErrorCodeClusterUnavailable, got %d", code)
			}
		})
	}
}

// TestMetricsAggregator_ClassifyError_AuthenticationFailed checks classification of auth errors
func TestMetricsAggregator_ClassifyError_AuthenticationFailed(t *testing.T) {
	// Arrange
	aggregator := &MetricsAggregator{}

	testCases := []struct {
		name  string
		error string
	}{
		{"401", "Unauthorized: 401"},
		{"unauthorized", "unauthorized to access metrics API"},
		{"authentication", "authentication failed: invalid credentials"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			err := &testErr{message: tc.error}
			code := aggregator.classifyError(err)

			// Assert
			if code != ErrorCodeAuthenticationFailed {
				t.Errorf("Expected ErrorCodeAuthenticationFailed, got %d", code)
			}
		})
	}
}

// TestMetricsAggregator_ClassifyError_PermissionDenied checks classification of permission errors
func TestMetricsAggregator_ClassifyError_PermissionDenied(t *testing.T) {
	// Arrange
	aggregator := &MetricsAggregator{}

	testCases := []struct {
		name  string
		error string
	}{
		{"403", "Forbidden: 403"},
		{"forbidden", "forbidden: insufficient permissions"},
		{"permission denied", "permission denied to access resource"},
		// RBAC error with "cluster scope" - should match PERMISSION_DENIED, not CLUSTER_UNAVAILABLE
		{"rbac forbidden with cluster scope", `pods.metrics.k8s.io is forbidden: User "system:serviceaccount:default:dev" cannot list resource "pods" in API group "metrics.k8s.io" at the cluster scope`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			err := &testErr{message: tc.error}
			code := aggregator.classifyError(err)

			// Assert
			if code != ErrorCodePermissionDenied {
				t.Errorf("Expected ErrorCodePermissionDenied, got %d", code)
			}
		})
	}
}

// TestMetricsAggregator_ClassifyError_Unspecified checks the fallback to unspecified
func TestMetricsAggregator_ClassifyError_Unspecified(t *testing.T) {
	// Arrange
	aggregator := &MetricsAggregator{}

	testCases := []struct {
		name  string
		error string
	}{
		{"unknown error", "some unknown error occurred"},
		{"generic failure", "operation failed"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Act
			err := &testErr{message: tc.error}
			code := aggregator.classifyError(err)

			// Assert
			if code != ErrorCodeUnspecified {
				t.Errorf("Expected ErrorCodeUnspecified, got %d", code)
			}
		})
	}
}

// TestMetricsAggregator_ClassifyError_Nil checks handling of nil
func TestMetricsAggregator_ClassifyError_Nil(t *testing.T) {
	// Arrange
	aggregator := &MetricsAggregator{}

	// Act
	code := aggregator.classifyError(nil)

	// Assert
	if code != ErrorCodeUnspecified {
		t.Errorf("Expected ErrorCodeUnspecified for nil error, got %d", code)
	}
}

// testErr - helper struct for tests
type testErr struct {
	message string
}

func (e *testErr) Error() string {
	return e.message
}

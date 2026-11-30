package operations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestParseGVR removed: the ParseGVR method was removed from OperationHandler.
// ParseGVR is centralized in ClusterManager.ParseGVR (3-tier architecture).
// The ParseGVR tests live in internal/kubernetes/cluster_test.go.

// TestNewOperationHandler tests handler creation
func TestNewOperationHandler(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := NewOperationHandler(nil, nil, "", logger)
	assert.NotNil(t, handler)
	assert.NotNil(t, handler.logger)
}

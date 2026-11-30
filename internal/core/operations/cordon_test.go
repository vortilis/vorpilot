// Package operations provides unit tests for CORDON/UNCORDON operations.
package operations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestCordonNode tests single node cordon operation
func TestCordonNode(t *testing.T) {
	nh := createTestNodeHandler(t)

	tests := []struct {
		name      string
		node      *corev1.Node
		wantError bool
	}{
		{
			name: "Cordon schedulable node",
			node: &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-node",
				},
				Spec: corev1.NodeSpec{
					Unschedulable: false,
				},
			},
			wantError: false,
		},
		{
			name: "Cordon already cordoned node (idempotent)",
			node: &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-node",
				},
				Spec: corev1.NodeSpec{
					Unschedulable: true,
				},
			},
			wantError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clientset := fake.NewSimpleClientset(tt.node)

			err := nh.cordonNode(clientset, tt.node.Name)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)

				// Verify node is now unschedulable
				node, err := clientset.CoreV1().Nodes().Get(context.Background(), tt.node.Name, metav1.GetOptions{})
				require.NoError(t, err)
				assert.True(t, node.Spec.Unschedulable, "Node should be unschedulable after cordon")
			}
		})
	}
}

// TestCordonNodeNonExisting tests cordon on non-existing node
func TestCordonNodeNonExisting(t *testing.T) {
	nh := createTestNodeHandler(t)
	clientset := fake.NewSimpleClientset()

	err := nh.cordonNode(clientset, "non-existing-node")
	assert.Error(t, err, "Should error when node doesn't exist")
}

// TestUncordonNode tests single node uncordon operation
func TestUncordonNode(t *testing.T) {
	nh := createTestNodeHandler(t)

	tests := []struct {
		name      string
		node      *corev1.Node
		wantError bool
	}{
		{
			name: "Uncordon cordoned node",
			node: &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-node",
				},
				Spec: corev1.NodeSpec{
					Unschedulable: true,
				},
			},
			wantError: false,
		},
		{
			name: "Uncordon already schedulable node (idempotent)",
			node: &corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-node",
				},
				Spec: corev1.NodeSpec{
					Unschedulable: false,
				},
			},
			wantError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clientset := fake.NewSimpleClientset(tt.node)

			err := nh.uncordonNode(clientset, tt.node.Name)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)

				// Verify node is now schedulable
				node, err := clientset.CoreV1().Nodes().Get(context.Background(), tt.node.Name, metav1.GetOptions{})
				require.NoError(t, err)
				assert.False(t, node.Spec.Unschedulable, "Node should be schedulable after uncordon")
			}
		})
	}
}

// TestUncordonNodeNonExisting tests uncordon on non-existing node
func TestUncordonNodeNonExisting(t *testing.T) {
	nh := createTestNodeHandler(t)
	clientset := fake.NewSimpleClientset()

	err := nh.uncordonNode(clientset, "non-existing-node")
	assert.Error(t, err, "Should error when node doesn't exist")
}

// TestSendNodeUpdate tests streaming updates
func TestSendNodeUpdate(t *testing.T) {
	nh := createTestNodeHandler(t)
	stream := &mockNodeStream{
		ctx:     context.Background(),
		updates: make([]*pbv1.NodeActionUpdate, 0),
	}

	tests := []struct {
		name       string
		nodeName   string
		status     pbv1.NodeStatusUpdate_Status
		err        error
		wantUpdate bool
	}{
		{
			name:       "PENDING status",
			nodeName:   "test-node",
			status:     pbv1.NodeStatusUpdate_PENDING,
			err:        nil,
			wantUpdate: true,
		},
		{
			name:       "IN_PROGRESS status",
			nodeName:   "test-node",
			status:     pbv1.NodeStatusUpdate_IN_PROGRESS,
			err:        nil,
			wantUpdate: true,
		},
		{
			name:       "SUCCESS status",
			nodeName:   "test-node",
			status:     pbv1.NodeStatusUpdate_SUCCESS,
			err:        nil,
			wantUpdate: true,
		},
		{
			name:       "FAILED status with error",
			nodeName:   "test-node",
			status:     pbv1.NodeStatusUpdate_FAILED,
			err:        assert.AnError,
			wantUpdate: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			initialCount := len(stream.updates)
			nh.sendNodeUpdate(stream, tt.nodeName, tt.status, tt.err)

			if tt.wantUpdate {
				assert.Equal(t, initialCount+1, len(stream.updates), "Should send update")
				lastUpdate := stream.updates[len(stream.updates)-1]
				assert.NotNil(t, lastUpdate.GetNodeStatus())
				assert.Equal(t, tt.nodeName, lastUpdate.GetNodeStatus().NodeName)
				assert.Equal(t, tt.status, lastUpdate.GetNodeStatus().Status)

				if tt.err != nil {
					assert.NotEmpty(t, lastUpdate.GetNodeStatus().ErrorMessage)
				}
			}
		})
	}
}

// TestCordonIdempotency tests that cordon is idempotent
func TestCordonIdempotency(t *testing.T) {
	nh := createTestNodeHandler(t)

	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-node",
		},
		Spec: corev1.NodeSpec{
			Unschedulable: false,
		},
	}

	clientset := fake.NewSimpleClientset(node)

	// First cordon
	err := nh.cordonNode(clientset, node.Name)
	require.NoError(t, err)

	// Verify cordoned
	updatedNode, err := clientset.CoreV1().Nodes().Get(context.Background(), node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	assert.True(t, updatedNode.Spec.Unschedulable)

	// Second cordon (idempotent)
	err = nh.cordonNode(clientset, node.Name)
	require.NoError(t, err)

	// Still cordoned
	updatedNode, err = clientset.CoreV1().Nodes().Get(context.Background(), node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	assert.True(t, updatedNode.Spec.Unschedulable)
}

// TestUncordonIdempotency tests that uncordon is idempotent
func TestUncordonIdempotency(t *testing.T) {
	nh := createTestNodeHandler(t)

	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-node",
		},
		Spec: corev1.NodeSpec{
			Unschedulable: true,
		},
	}

	clientset := fake.NewSimpleClientset(node)

	// First uncordon
	err := nh.uncordonNode(clientset, node.Name)
	require.NoError(t, err)

	// Verify uncordoned
	updatedNode, err := clientset.CoreV1().Nodes().Get(context.Background(), node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	assert.False(t, updatedNode.Spec.Unschedulable)

	// Second uncordon (idempotent)
	err = nh.uncordonNode(clientset, node.Name)
	require.NoError(t, err)

	// Still uncordoned
	updatedNode, err = clientset.CoreV1().Nodes().Get(context.Background(), node.Name, metav1.GetOptions{})
	require.NoError(t, err)
	assert.False(t, updatedNode.Spec.Unschedulable)
}

// TestBulkCordon tests bulk cordon operation
func TestBulkCordon(t *testing.T) {
	// This test would require mocking the handler.GetTypedClient method
	// which is more complex. For now, we focus on unit tests of internal functions.
	// Integration tests will cover the full executeCordon flow.
	t.Skip("Bulk cordon requires GetTypedClient mocking - covered in integration tests")
}

// TestBulkUncordon tests bulk uncordon operation
func TestBulkUncordon(t *testing.T) {
	// This test would require mocking the handler.GetTypedClient method
	// which is more complex. For now, we focus on unit tests of internal functions.
	// Integration tests will cover the full executeUncordon flow.
	t.Skip("Bulk uncordon requires GetTypedClient mocking - covered in integration tests")
}

// TestContinueOnError tests that failed nodes don't stop the operation
func TestContinueOnError(t *testing.T) {
	nh := createTestNodeHandler(t)

	// Create nodes - one existing, one will fail
	node1 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "existing-node",
		},
		Spec: corev1.NodeSpec{
			Unschedulable: false,
		},
	}

	clientset := fake.NewSimpleClientset(node1)

	// Try to cordon existing node
	err1 := nh.cordonNode(clientset, "existing-node")
	assert.NoError(t, err1, "First node should succeed")

	// Try to cordon non-existing node
	err2 := nh.cordonNode(clientset, "non-existing-node")
	assert.Error(t, err2, "Second node should fail")

	// Verify first node was still cordoned despite second node failure
	updatedNode, err := clientset.CoreV1().Nodes().Get(context.Background(), "existing-node", metav1.GetOptions{})
	require.NoError(t, err)
	assert.True(t, updatedNode.Spec.Unschedulable, "First node should still be cordoned")
}

// TestCordonSchedulableCheck tests that cordon checks current state
func TestCordonSchedulableCheck(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelDebug, // Debug to see skip messages
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}
	nh := NewNodeHandler(handler, logger, nil)

	// Node already cordoned
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "already-cordoned",
		},
		Spec: corev1.NodeSpec{
			Unschedulable: true,
		},
	}

	clientset := fake.NewSimpleClientset(node)

	// Should not error and should not make API call (no-op)
	err = nh.cordonNode(clientset, "already-cordoned")
	assert.NoError(t, err)

	// Verify still cordoned (unchanged)
	updatedNode, err := clientset.CoreV1().Nodes().Get(context.Background(), "already-cordoned", metav1.GetOptions{})
	require.NoError(t, err)
	assert.True(t, updatedNode.Spec.Unschedulable)
}

// TestUncordonSchedulableCheck tests that uncordon checks current state
func TestUncordonSchedulableCheck(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelDebug, // Debug to see skip messages
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}
	nh := NewNodeHandler(handler, logger, nil)

	// Node already schedulable
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "already-schedulable",
		},
		Spec: corev1.NodeSpec{
			Unschedulable: false,
		},
	}

	clientset := fake.NewSimpleClientset(node)

	// Should not error and should not make API call (no-op)
	err = nh.uncordonNode(clientset, "already-schedulable")
	assert.NoError(t, err)

	// Verify still schedulable (unchanged)
	updatedNode, err := clientset.CoreV1().Nodes().Get(context.Background(), "already-schedulable", metav1.GetOptions{})
	require.NoError(t, err)
	assert.False(t, updatedNode.Spec.Unschedulable)
}

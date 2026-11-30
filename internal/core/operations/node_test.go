// Package operations provides unit tests for node operations.
package operations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// createTestNodeHandler creates a NodeHandler for testing
func createTestNodeHandler(t *testing.T) *NodeHandler {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	clusterManager := &kubernetes.ClusterManager{}
	handler := &OperationHandler{
		clusterManager: clusterManager,
		logger:         logger,
	}

	return NewNodeHandler(handler, logger, nil)
}

// mockNodeStream is a simple mock for ActionService_ExecuteNodeActionServer
type mockNodeStream struct {
	ctx     context.Context
	updates []*pbv1.NodeActionUpdate
}

func (m *mockNodeStream) Send(update *pbv1.NodeActionUpdate) error {
	m.updates = append(m.updates, update)
	return nil
}

func (m *mockNodeStream) Context() context.Context {
	if m.ctx == nil {
		return context.Background()
	}
	return m.ctx
}

func (m *mockNodeStream) SendMsg(interface{}) error {
	return nil
}

func (m *mockNodeStream) RecvMsg(interface{}) error {
	return nil
}

func (m *mockNodeStream) SetHeader(metadata.MD) error {
	return nil
}

func (m *mockNodeStream) SendHeader(metadata.MD) error {
	return nil
}

func (m *mockNodeStream) SetTrailer(metadata.MD) {
}

// TestNewNodeHandler tests NodeHandler creation
func TestNewNodeHandler(t *testing.T) {
	nh := createTestNodeHandler(t)
	assert.NotNil(t, nh)
	assert.NotNil(t, nh.handler)
	assert.NotNil(t, nh.logger)
	assert.NotNil(t, nh.clusterManager)
}

// TestNodeValidateRequest tests request validation
func TestNodeValidateRequest(t *testing.T) {
	nh := createTestNodeHandler(t)

	tests := []struct {
		name      string
		req       *pbv1.NodeActionRequest
		wantError bool
		errorCode codes.Code
	}{
		{
			name: "Valid request with label selector",
			req: &pbv1.NodeActionRequest{
				ClusterId: "test-cluster",
				Action:    pbv1.NodeActionRequest_CORDON,
				TargetSelector: &pbv1.NodeActionRequest_LabelSelector{
					LabelSelector: "node-role.kubernetes.io/worker=true",
				},
			},
			wantError: false,
		},
		{
			name: "Valid request with names",
			req: &pbv1.NodeActionRequest{
				ClusterId: "test-cluster",
				Action:    pbv1.NodeActionRequest_UNCORDON,
				TargetSelector: &pbv1.NodeActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{"worker-01", "worker-02"},
					},
				},
			},
			wantError: false,
		},
		{
			name: "Missing cluster_id",
			req: &pbv1.NodeActionRequest{
				Action: pbv1.NodeActionRequest_CORDON,
				TargetSelector: &pbv1.NodeActionRequest_LabelSelector{
					LabelSelector: "node-role=worker",
				},
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
		},
		{
			name: "Missing target selector",
			req: &pbv1.NodeActionRequest{
				ClusterId: "test-cluster",
				Action:    pbv1.NodeActionRequest_CORDON,
			},
			wantError: true,
			errorCode: codes.InvalidArgument,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := nh.validateRequest(tt.req)
			if tt.wantError {
				assert.Error(t, err)
				if tt.errorCode != 0 {
					st, ok := status.FromError(err)
					assert.True(t, ok)
					assert.Equal(t, tt.errorCode, st.Code())
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestGetTargetNodes tests node target resolution
func TestGetTargetNodes(t *testing.T) {
	nh := createTestNodeHandler(t)

	// Create fake clientset with test nodes
	node1 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "worker-01",
			Labels: map[string]string{
				"node-role.kubernetes.io/worker": "true",
			},
		},
	}
	node2 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "worker-02",
			Labels: map[string]string{
				"node-role.kubernetes.io/worker": "true",
			},
		},
	}
	node3 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "master-01",
			Labels: map[string]string{
				"node-role.kubernetes.io/master": "true",
			},
		},
		Spec: corev1.NodeSpec{
			Unschedulable: false,
		},
	}

	clientset := fake.NewSimpleClientset(node1, node2, node3)

	tests := []struct {
		name          string
		req           *pbv1.NodeActionRequest
		expectedNodes []string
		wantError     bool
	}{
		{
			name: "Label selector - worker nodes",
			req: &pbv1.NodeActionRequest{
				TargetSelector: &pbv1.NodeActionRequest_LabelSelector{
					LabelSelector: "node-role.kubernetes.io/worker=true",
				},
			},
			expectedNodes: []string{"worker-01", "worker-02"},
			wantError:     false,
		},
		{
			name: "Field selector - schedulable nodes (fake clientset returns all)",
			req: &pbv1.NodeActionRequest{
				TargetSelector: &pbv1.NodeActionRequest_FieldSelector{
					FieldSelector: "spec.unschedulable=false",
				},
			},
			// Note: fake clientset doesn't fully support field selectors, returns all nodes
			expectedNodes: []string{"master-01", "worker-01", "worker-02"},
			wantError:     false,
		},
		{
			name: "Names list",
			req: &pbv1.NodeActionRequest{
				TargetSelector: &pbv1.NodeActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{"worker-01", "master-01"},
					},
				},
			},
			expectedNodes: []string{"worker-01", "master-01"},
			wantError:     false,
		},
		{
			name: "Empty names list",
			req: &pbv1.NodeActionRequest{
				TargetSelector: &pbv1.NodeActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{},
					},
				},
			},
			expectedNodes: nil,
			wantError:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nodes, err := nh.getTargetNodes(context.Background(), clientset, tt.req)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.ElementsMatch(t, tt.expectedNodes, nodes)
			}
		})
	}
}

// TestValidateNodeExists tests node existence validation
func TestValidateNodeExists(t *testing.T) {
	nh := createTestNodeHandler(t)

	// Create fake clientset with one node
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "existing-node",
		},
	}
	clientset := fake.NewSimpleClientset(node)

	tests := []struct {
		name      string
		nodeName  string
		wantError bool
	}{
		{
			name:      "Existing node",
			nodeName:  "existing-node",
			wantError: false,
		},
		{
			name:      "Non-existing node",
			nodeName:  "non-existing-node",
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := nh.validateNodeExists(clientset, tt.nodeName)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestIsNodeSchedulable tests schedulability check
func TestIsNodeSchedulable(t *testing.T) {
	nh := createTestNodeHandler(t)

	tests := []struct {
		name                string
		node                *corev1.Node
		expectedSchedulable bool
	}{
		{
			name: "Schedulable node",
			node: &corev1.Node{
				Spec: corev1.NodeSpec{
					Unschedulable: false,
				},
			},
			expectedSchedulable: true,
		},
		{
			name: "Unschedulable node (cordoned)",
			node: &corev1.Node{
				Spec: corev1.NodeSpec{
					Unschedulable: true,
				},
			},
			expectedSchedulable: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := nh.isNodeSchedulable(tt.node)
			assert.Equal(t, tt.expectedSchedulable, result)
		})
	}
}

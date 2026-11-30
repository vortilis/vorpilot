// Package operations provides simple unit tests for RESTART operation.
package operations

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestRestartWorkload_PatchFormat tests the restart patch format
func TestRestartWorkload_PatchFormat(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	// Create a mock deployment
	deployment := &unstructured.Unstructured{}
	deployment.SetAPIVersion("apps/v1")
	deployment.SetKind("Deployment")
	deployment.SetName("test-deploy")
	deployment.SetNamespace("default")

	scheme := runtime.NewScheme()
	client := fake.NewSimpleDynamicClient(scheme, deployment)

	gvr := schema.GroupVersionResource{
		Group:    "apps",
		Version:  "v1",
		Resource: "deployments",
	}

	ctx := context.Background()

	// Execute restart
	err := wh.restartWorkload(ctx, client, "default", gvr, "test-deploy")
	require.NoError(t, err)

	// Get the patched resource
	patched, err := client.Resource(gvr).Namespace("default").Get(ctx, "test-deploy", metav1.GetOptions{})
	require.NoError(t, err)

	// Verify annotation was added
	annotations, found, err := unstructured.NestedStringMap(patched.Object, "spec", "template", "metadata", "annotations")
	require.NoError(t, err)
	require.True(t, found, "annotations should exist")

	restartedAt, exists := annotations["kubectl.kubernetes.io/restartedAt"]
	assert.True(t, exists, "restartedAt annotation should exist")
	assert.NotEmpty(t, restartedAt)

	// Verify RFC3339 timestamp format
	_, err = time.Parse(time.RFC3339, restartedAt)
	assert.NoError(t, err, "timestamp should be valid RFC3339")
}

// TestWorkloadActionRequest_ReplicaSetValidation tests validation
func TestWorkloadActionRequest_ReplicaSetValidation(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	req := &pbv1.WorkloadActionRequest{
		ClusterId:    "test",
		Namespace:    "default",
		WorkloadType: pbv1.WorkloadType_REPLICASET,
		Action:       pbv1.WorkloadActionType_RESTART,
		TargetSelector: &pbv1.WorkloadActionRequest_LabelSelector{
			LabelSelector: "app=test",
		},
	}

	// validateActionParams should reject ReplicaSet
	err := wh.validateActionParams(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ReplicaSet does not support RESTART")
}

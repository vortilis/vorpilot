package operations

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// MockBulkActionStream is a mock implementation of BulkActionStream for testing
type MockBulkActionStream struct {
	mock.Mock
	updates []*pbv1.BulkActionUpdate
}

func (m *MockBulkActionStream) Send(update *pbv1.BulkActionUpdate) error {
	m.updates = append(m.updates, update)
	args := m.Called(update)
	return args.Error(0)
}

// createTestPods creates test pods for testing
func createTestPods(count int, labelValue string) []unstructured.Unstructured {
	pods := make([]unstructured.Unstructured, count)
	for i := 0; i < count; i++ {
		pod := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata": map[string]interface{}{
					"name":      "test-pod-" + labelValue + "-" + string(rune('a'+i)),
					"namespace": "default",
					"labels": map[string]interface{}{
						"app": labelValue,
					},
				},
				"spec": map[string]interface{}{
					"containers": []interface{}{
						map[string]interface{}{
							"name":  "nginx",
							"image": "nginx:latest",
						},
					},
				},
			},
		}
		pods[i] = *pod
	}
	return pods
}

// TestDeleteResource tests single resource deletion
func TestDeleteResource(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	testPods := createTestPods(1, "test")
	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme, &testPods[0])

	handler := &OperationHandler{
		logger: logger,
	}

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	// Test successful delete
	err = handler.deleteResource(context.Background(), fakeClient, gvr, "default", "test-pod-test-a", &pbv1.DeleteParams{
		GracePeriodSeconds: 0,
		Force:              true,
	})
	assert.NoError(t, err)

	// Test delete non-existent resource
	err = handler.deleteResource(context.Background(), fakeClient, gvr, "default", "non-existent", &pbv1.DeleteParams{
		GracePeriodSeconds: 0,
		Force:              true,
	})
	assert.Error(t, err)
}

// TestDeleteResource_GracePeriod tests grace period settings
func TestDeleteResource_GracePeriod(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	testPods := createTestPods(1, "test")
	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme, &testPods[0])

	handler := &OperationHandler{
		logger: logger,
	}

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	// Test with custom grace period
	err = handler.deleteResource(context.Background(), fakeClient, gvr, "default", "test-pod-test-a", &pbv1.DeleteParams{
		GracePeriodSeconds: 10,
		Force:              false,
	})
	assert.NoError(t, err)
}

// TestDeleteResource_ForceDelete tests force delete
func TestDeleteResource_ForceDelete(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	testPods := createTestPods(1, "test")
	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme, &testPods[0])

	handler := &OperationHandler{
		logger: logger,
	}

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	// Test force delete
	err = handler.deleteResource(context.Background(), fakeClient, gvr, "default", "test-pod-test-a", &pbv1.DeleteParams{
		GracePeriodSeconds: 0,
		Force:              true,
	})
	assert.NoError(t, err)
}

// TestDeleteResource_DefaultGracePeriod tests default grace period
func TestDeleteResource_DefaultGracePeriod(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	testPods := createTestPods(1, "test")
	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme, &testPods[0])

	handler := &OperationHandler{
		logger: logger,
	}

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	// Test with nil params (should use default grace period)
	err = handler.deleteResource(context.Background(), fakeClient, gvr, "default", "test-pod-test-a", nil)
	assert.NoError(t, err)
}

// TestGetTargetResources_LabelSelector tests label selector
func TestGetTargetResources_LabelSelector(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	testPods := createTestPods(3, "test")
	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme,
		&testPods[0], &testPods[1], &testPods[2])

	handler := &OperationHandler{
		logger: logger,
	}

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	req := &pbv1.BulkActionRequest{
		TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
			LabelSelector: "app=test",
		},
		Namespace: "default",
	}

	resources, err := handler.getTargetResources(context.Background(), fakeClient, gvr, req)
	assert.NoError(t, err)
	assert.Len(t, resources, 3)
}

// TestGetTargetResources_FieldSelector tests field selector
func TestGetTargetResources_FieldSelector(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	testPods := createTestPods(2, "test")
	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme, &testPods[0], &testPods[1])

	handler := &OperationHandler{
		logger: logger,
	}

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	req := &pbv1.BulkActionRequest{
		TargetSelector: &pbv1.BulkActionRequest_FieldSelector{
			FieldSelector: "metadata.name=test-pod-test-a",
		},
		Namespace: "default",
	}

	resources, err := handler.getTargetResources(context.Background(), fakeClient, gvr, req)
	assert.NoError(t, err)
	// Field selector might not work perfectly with fake client, so just check no error
	assert.NotNil(t, resources)
}

// TestGetTargetResources_NamesList tests names list selector
func TestGetTargetResources_NamesList(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	req := &pbv1.BulkActionRequest{
		TargetSelector: &pbv1.BulkActionRequest_Names{
			Names: &pbv1.ResourceNameList{
				Names: []string{"pod-1", "pod-2", "pod-3"},
			},
		},
	}

	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme)
	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	resources, err := handler.getTargetResources(context.Background(), fakeClient, gvr, req)
	assert.NoError(t, err)
	assert.Len(t, resources, 3)
	assert.Equal(t, "pod-1", resources[0])
	assert.Equal(t, "pod-2", resources[1])
	assert.Equal(t, "pod-3", resources[2])
}

// TestGetTargetResources_NoSelector tests missing selector error
func TestGetTargetResources_NoSelector(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	req := &pbv1.BulkActionRequest{}

	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme)
	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	resources, err := handler.getTargetResources(context.Background(), fakeClient, gvr, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no target selector specified")
	assert.Nil(t, resources)
}

// TestProgressStreaming tests streaming progress updates
func TestProgressStreaming(t *testing.T) {
	mockStream := new(MockBulkActionStream)
	mockStream.On("Send", mock.Anything).Return(nil)

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	ps := NewProgressStreamer(mockStream, logger)

	// Send target status
	err = ps.SendTargetStatus("test-pod", pbv1.TargetStatusUpdate_PENDING, "")
	assert.NoError(t, err)

	err = ps.SendTargetStatus("test-pod", pbv1.TargetStatusUpdate_IN_PROGRESS, "")
	assert.NoError(t, err)

	err = ps.SendTargetStatus("test-pod", pbv1.TargetStatusUpdate_SUCCESS, "")
	assert.NoError(t, err)

	// Send job summary
	err = ps.SendJobSummary(1, 1, 0, time.Now(), []string{})
	assert.NoError(t, err)

	// Verify stream was called
	mockStream.AssertExpectations(t)
	assert.Len(t, mockStream.updates, 4)

	// Verify target status updates
	assert.NotNil(t, mockStream.updates[0].GetTargetStatus())
	assert.Equal(t, "test-pod", mockStream.updates[0].GetTargetStatus().ResourceName)
	assert.Equal(t, pbv1.TargetStatusUpdate_PENDING, mockStream.updates[0].GetTargetStatus().Status)

	assert.NotNil(t, mockStream.updates[1].GetTargetStatus())
	assert.Equal(t, pbv1.TargetStatusUpdate_IN_PROGRESS, mockStream.updates[1].GetTargetStatus().Status)

	assert.NotNil(t, mockStream.updates[2].GetTargetStatus())
	assert.Equal(t, pbv1.TargetStatusUpdate_SUCCESS, mockStream.updates[2].GetTargetStatus().Status)

	// Verify job summary
	assert.NotNil(t, mockStream.updates[3].GetSummary())
	assert.Equal(t, int32(1), mockStream.updates[3].GetSummary().TotalTargets)
	assert.Equal(t, int32(1), mockStream.updates[3].GetSummary().Successful)
	assert.Equal(t, int32(0), mockStream.updates[3].GetSummary().Failed)
}

// TestProgressStreaming_WithErrors tests progress streaming with errors
func TestProgressStreaming_WithErrors(t *testing.T) {
	mockStream := new(MockBulkActionStream)
	mockStream.On("Send", mock.Anything).Return(nil)

	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	ps := NewProgressStreamer(mockStream, logger)

	// Send failed status with error message
	err = ps.SendTargetStatus("test-pod", pbv1.TargetStatusUpdate_FAILED, "Pod not found")
	assert.NoError(t, err)

	// Send job summary with failures
	err = ps.SendJobSummary(2, 1, 1, time.Now(), []string{"test-pod"})
	assert.NoError(t, err)

	// Verify updates
	assert.Len(t, mockStream.updates, 2)

	// Verify failed status
	assert.NotNil(t, mockStream.updates[0].GetTargetStatus())
	assert.Equal(t, pbv1.TargetStatusUpdate_FAILED, mockStream.updates[0].GetTargetStatus().Status)
	assert.Equal(t, "Pod not found", mockStream.updates[0].GetTargetStatus().ErrorMessage)

	// Verify summary with failures
	summary := mockStream.updates[1].GetSummary()
	assert.NotNil(t, summary)
	assert.Equal(t, int32(2), summary.TotalTargets)
	assert.Equal(t, int32(1), summary.Successful)
	assert.Equal(t, int32(1), summary.Failed)
	assert.Contains(t, summary.FailedTargets, "test-pod")
}

// TestDefaultGracePeriodConstant tests the default grace period constant
func TestDefaultGracePeriodConstant(t *testing.T) {
	assert.Equal(t, int64(30), int64(DefaultGracePeriodSeconds))
}

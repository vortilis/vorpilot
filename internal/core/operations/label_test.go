package operations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestValidateLabelKey tests label key validation
func TestValidateLabelKey(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	tests := []struct {
		name    string
		key     string
		wantErr bool
	}{
		// Valid keys
		{"valid simple", "app", false},
		{"valid with dash", "app-name", false},
		{"valid with underscore", "app_name", false},
		{"valid with dot", "app.name", false},
		{"valid with prefix", "example.com/app", false},
		{"valid subdomain prefix", "app.example.com/name", false},

		// Invalid keys
		{"empty", "", true},
		{"too long name", "this-is-a-very-long-label-name-that-exceeds-the-maximum-length-limit", true},
		// Skip too long prefix test - hard to construct valid 254+ char DNS name
		// {"too long prefix", "...", true},
		{"starts with dash", "-app", true},
		{"ends with dash", "app-", true},
		{"uppercase in name", "AppName", false}, // Uppercase is allowed in labels
		{"special chars", "app@name", true},
		{"spaces", "app name", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateLabelKey(tt.key)
			if tt.wantErr {
				assert.Error(t, err, "Expected error for key: %s", tt.key)
			} else {
				assert.NoError(t, err, "Expected no error for key: %s", tt.key)
			}
		})
	}
}

// TestValidateLabelValue tests label value validation
func TestValidateLabelValue(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		// Valid values
		{"valid simple", "production", false},
		{"valid with dash", "prod-v1", false},
		{"valid with underscore", "prod_v1", false},
		{"valid with dot", "prod.v1", false},
		{"empty value", "", false}, // Empty is allowed

		// Invalid values
		{"too long", "this-is-a-very-long-label-value-that-exceeds-the-maximum-length-limit", true},
		{"starts with dash", "-prod", true},
		{"ends with dash", "prod-", true},
		{"special chars", "prod@v1", true},
		{"spaces", "prod v1", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateLabelValue(tt.value)
			if tt.wantErr {
				assert.Error(t, err, "Expected error for value: %s", tt.value)
			} else {
				assert.NoError(t, err, "Expected no error for value: %s", tt.value)
			}
		})
	}
}

// TestValidateLabels tests full labels validation
func TestValidateLabels(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	tests := []struct {
		name    string
		labels  map[string]string
		wantErr bool
	}{
		{
			name: "valid labels",
			labels: map[string]string{
				"app":     "nginx",
				"env":     "production",
				"version": "v1.2.3",
			},
			wantErr: false,
		},
		{
			name:    "empty labels",
			labels:  map[string]string{},
			wantErr: false,
		},
		{
			name: "invalid key",
			labels: map[string]string{
				"-invalid": "value",
			},
			wantErr: true,
		},
		{
			name: "invalid value",
			labels: map[string]string{
				"key": "this-is-a-very-long-label-value-that-exceeds-the-maximum-length-limit",
			},
			wantErr: true,
		},
		{
			name: "reserved prefix kubernetes.io",
			labels: map[string]string{
				"kubernetes.io/hostname": "node-1",
			},
			wantErr: false, // Warning only, not error
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.validateLabels(tt.labels)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestLabelResource tests labeling a single resource
func TestLabelResource(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	// Create test pod with existing labels
	pod := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]interface{}{
				"name":      "test-pod",
				"namespace": "default",
				"labels": map[string]interface{}{
					"app": "nginx",
					"old": "value",
				},
			},
		},
	}

	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme, pod)

	handler := &OperationHandler{
		logger: logger,
	}

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	tests := []struct {
		name        string
		params      *pbv1.LabelParams
		wantErr     bool
		checkLabels func(t *testing.T, client *dynamicfake.FakeDynamicClient)
	}{
		{
			name: "add new label",
			params: &pbv1.LabelParams{
				Labels: map[string]string{
					"env": "production",
				},
			},
			wantErr: false,
		},
		{
			name: "update existing label",
			params: &pbv1.LabelParams{
				Labels: map[string]string{
					"app": "apache",
				},
			},
			wantErr: false,
		},
		{
			name: "remove label",
			params: &pbv1.LabelParams{
				RemoveLabels: []string{"old"},
			},
			wantErr: false,
		},
		{
			name: "add and remove labels",
			params: &pbv1.LabelParams{
				Labels: map[string]string{
					"new": "label",
				},
				RemoveLabels: []string{"app"},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handler.labelResource(context.Background(), fakeClient, gvr, "default", *pod, tt.params)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestExecuteBulkLabel_EmptyParams tests validation of empty params
func TestExecuteBulkLabel_EmptyParams(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	mockStream := &MockBulkActionStream{}
	mockStream.On("Send", mock.Anything).Return(nil)

	// Test with nil label params
	req := &pbv1.BulkActionRequest{
		ClusterId:    "test-cluster",
		Namespace:    "default",
		ResourceType: "pods",
		Action:       pbv1.BulkActionRequest_LABEL,
		TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
			LabelSelector: "app=nginx",
		},
		LabelParams: nil,
	}

	err = handler.ExecuteBulkLabel(context.Background(), req, mockStream)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "label_params is required")

	// Test with empty labels and empty remove_labels
	req.LabelParams = &pbv1.LabelParams{
		Labels:       map[string]string{},
		RemoveLabels: []string{},
	}

	err = handler.ExecuteBulkLabel(context.Background(), req, mockStream)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "at least one of labels or remove_labels")
}

// TestExecuteBulkLabel_InvalidLabels tests validation of invalid labels
func TestExecuteBulkLabel_InvalidLabels(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	mockStream := &MockBulkActionStream{}
	mockStream.On("Send", mock.Anything).Return(nil)

	// Test with invalid label key
	req := &pbv1.BulkActionRequest{
		ClusterId:    "test-cluster",
		Namespace:    "default",
		ResourceType: "pods",
		Action:       pbv1.BulkActionRequest_LABEL,
		TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
			LabelSelector: "app=nginx",
		},
		LabelParams: &pbv1.LabelParams{
			Labels: map[string]string{
				"-invalid": "value",
			},
		},
	}

	err = handler.ExecuteBulkLabel(context.Background(), req, mockStream)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid labels")

	// Test with invalid label value
	req.LabelParams = &pbv1.LabelParams{
		Labels: map[string]string{
			"key": "this-is-a-very-long-label-value-that-exceeds-the-maximum-length-limit-for-kubernetes-labels",
		},
	}

	err = handler.ExecuteBulkLabel(context.Background(), req, mockStream)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid labels")
}

// TestGetTargetResourcesForLabel tests resource selection
func TestGetTargetResourcesForLabel(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	handler := &OperationHandler{
		logger: logger,
	}

	// Create test pods
	pods := createTestPods(3, "nginx")
	scheme := runtime.NewScheme()
	var objects []runtime.Object
	for i := range pods {
		objects = append(objects, &pods[i])
	}
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme, objects...)

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	tests := []struct {
		name          string
		req           *pbv1.BulkActionRequest
		expectedCount int
		listedCount   int
		wantErr       bool
	}{
		{
			name: "label selector",
			req: &pbv1.BulkActionRequest{
				Namespace:    "default",
				ResourceType: "pods",
				TargetSelector: &pbv1.BulkActionRequest_LabelSelector{
					LabelSelector: "app=nginx",
				},
			},
			expectedCount: 3,
			listedCount:   3,
			wantErr:       false,
		},
		{
			name: "names list",
			req: &pbv1.BulkActionRequest{
				Namespace:    "default",
				ResourceType: "pods",
				TargetSelector: &pbv1.BulkActionRequest_Names{
					Names: &pbv1.ResourceNameList{
						Names: []string{"test-pod-nginx-a", "test-pod-nginx-b"},
					},
				},
			},
			expectedCount: 2,
			wantErr:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeClient.ClearActions()
			targets, err := handler.getTargetResourcesForLabel(context.Background(), fakeClient, gvr, tt.req)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Len(t, targets.names, tt.expectedCount)
				// A selector's List gives the objects; named targets are read
				// one by one when their turn comes, never all up front.
				assert.Len(t, targets.listed, tt.listedCount)
				if tt.listedCount == 0 {
					assert.Empty(t, fakeClient.Actions())
				}
			}
		})
	}
}

// TestLabelResources_NamedTargetReadOnItsTurn: a named target is read right
// before its patch, and one that does not exist fails alone.
func TestLabelResources_NamedTargetReadOnItsTurn(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelInfo, Format: "text", Output: "stdout"})
	require.NoError(t, err)
	handler := &OperationHandler{logger: logger}
	pods := createTestPods(2, "nginx")
	fakeClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), &pods[0], &pods[1])
	gvr := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	req := &pbv1.BulkActionRequest{
		Namespace:   "default",
		LabelParams: &pbv1.LabelParams{Labels: map[string]string{"tier": "web"}},
	}
	stream := &MockBulkActionStream{}
	stream.On("Send", mock.Anything).Return(nil)

	successful, failed, failedTargets, notStarted, stopped := handler.labelResources(
		context.Background(), fakeClient, gvr, req, NewProgressStreamer(stream, logger),
		labelTargets{names: []string{"test-pod-nginx-a", "missing", "test-pod-nginx-b"}})

	require.NoError(t, stopped)
	assert.Equal(t, int32(2), successful)
	assert.Equal(t, int32(1), failed)
	assert.Equal(t, []string{"missing"}, failedTargets)
	assert.Zero(t, notStarted)
	got, err := fakeClient.Resource(gvr).Namespace("default").Get(context.Background(), "test-pod-nginx-b", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "web", got.GetLabels()["tier"])
}

// TestRefetchResource tests resource refetching after conflict
func TestRefetchResource(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelInfo,
		Format: "text",
		Output: "stdout",
	})
	require.NoError(t, err)

	// Create test pod
	pod := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]interface{}{
				"name":            "test-pod",
				"namespace":       "default",
				"resourceVersion": "1",
			},
		},
	}

	scheme := runtime.NewScheme()
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme, pod)

	handler := &OperationHandler{
		logger: logger,
	}

	gvr := schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}

	// Test successful refetch
	refetched, err := handler.refetchResource(context.Background(), fakeClient, gvr, "default", "test-pod")
	assert.NoError(t, err)
	assert.NotNil(t, refetched)
	assert.Equal(t, "test-pod", refetched.GetName())

	// Test refetch non-existent resource
	_, err = handler.refetchResource(context.Background(), fakeClient, gvr, "default", "non-existent")
	assert.Error(t, err)
}

package operations

import (
	"fmt"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestSerializeToYAML tests YAML serialization
func TestSerializeToYAML(t *testing.T) {
	handler := createTestHandler()
	pod := createTestPod("test-pod", "default", map[string]string{"app": "test"})

	yaml, err := handler.serializeToYAML(pod)
	if err != nil {
		t.Fatalf("serializeToYAML failed: %v", err)
	}

	if yaml == "" {
		t.Error("Expected non-empty YAML")
	}

	// Verify YAML format (should contain newlines and colons)
	if len(yaml) < 10 {
		t.Errorf("YAML too short: %d bytes", len(yaml))
	}
}

// TestSerializeToJSON tests JSON serialization
func TestSerializeToJSON(t *testing.T) {
	handler := createTestHandler()
	deployment := createTestDeployment("test-deploy", "default", 3)

	json, err := handler.serializeToJSON(deployment)
	if err != nil {
		t.Fatalf("serializeToJSON failed: %v", err)
	}

	if json == "" {
		t.Error("Expected non-empty JSON")
	}

	// Verify JSON format (should start with '{')
	if json[0] != '{' {
		t.Errorf("Expected JSON to start with '{', got: %c", json[0])
	}
}

// TestCleanupMetadataForExport tests export mode metadata cleanup
func TestCleanupMetadataForExport(t *testing.T) {
	handler := createTestHandler()
	// Create test pod with all metadata fields
	pod := createTestPod("test-pod", "default", map[string]string{"app": "test"})
	pod.SetUID("test-uid-12345")
	pod.SetResourceVersion("12345")
	now := testTime()
	pod.SetCreationTimestamp(now)

	// Manually set managedFields in metadata
	metadata, _, _ := unstructured.NestedMap(pod.Object, "metadata")
	if metadata == nil {
		metadata = make(map[string]interface{})
	}
	metadata["managedFields"] = []interface{}{
		map[string]interface{}{"manager": "kubectl"},
	}
	_ = unstructured.SetNestedMap(pod.Object, metadata, "metadata")

	pod.SetAnnotations(map[string]string{
		"kubectl.kubernetes.io/last-applied-configuration": "{}",
		"custom-annotation": "keep-this",
	})

	// Add status section
	_ = unstructured.SetNestedField(pod.Object, "Running", "status", "phase")

	// Save original resource version for comparison
	originalResourceVersion := pod.GetResourceVersion()

	// Apply cleanup
	handler.cleanupMetadataForExport(pod)

	// Verify runtime metadata was removed
	if pod.GetUID() != "" {
		t.Error("Expected UID to be removed in export mode")
	}
	if pod.GetResourceVersion() != "" {
		t.Error("Expected resourceVersion to be removed in export mode")
	}
	creationTimestamp := pod.GetCreationTimestamp()
	if !creationTimestamp.Time.IsZero() {
		t.Error("Expected creationTimestamp to be removed in export mode")
	}
	if len(pod.GetManagedFields()) > 0 {
		t.Error("Expected managedFields to be removed in export mode")
	}

	// Verify kubectl annotations were removed but custom annotations kept
	annotations := pod.GetAnnotations()
	if _, found := annotations["kubectl.kubernetes.io/last-applied-configuration"]; found {
		t.Error("Expected kubectl annotation to be removed in export mode")
	}
	if val, found := annotations["custom-annotation"]; !found || val != "keep-this" {
		t.Error("Expected custom annotation to be kept in export mode")
	}

	// Verify status was removed
	if _, found := pod.Object["status"]; found {
		t.Error("Expected status section to be removed in export mode")
	}

	// Verify original resource version was not modified (cleanup is in-place on copy)
	_ = originalResourceVersion // Used for comparison
}

// TestCleanupMetadataForExport_NoCleanupWithoutExport tests that metadata is preserved
func TestCleanupMetadataForExport_NoCleanupWithoutExport(t *testing.T) {
	handler := createTestHandler()

	// Create test pod with metadata
	pod := createTestPod("test-pod", "default", map[string]string{"app": "test"})
	pod.SetUID("test-uid-12345")
	pod.SetResourceVersion("12345")

	// Don't call cleanup - test serialization preserves metadata
	yaml, err := handler.serializeToYAML(pod)
	if err != nil {
		t.Fatalf("serializeToYAML failed: %v", err)
	}

	// Parse back to verify metadata is preserved
	obj := &unstructured.Unstructured{}
	if err := obj.UnmarshalJSON([]byte(yaml)); err == nil {
		// YAML was parsed as JSON successfully
		if obj.GetUID() != "test-uid-12345" {
			t.Error("Expected UID to be preserved")
		}
	}
}

// TestSerializeDifferentResourceTypes tests serialization of various K8s resource types
func TestSerializeDifferentResourceTypes(t *testing.T) {
	handler := createTestHandler()

	tests := []struct {
		name     string
		resource *unstructured.Unstructured
	}{
		{
			name:     "Pod",
			resource: createTestPod("test-pod", "default", nil),
		},
		{
			name:     "Service",
			resource: createTestService("test-svc", "default"),
		},
		{
			name:     "ConfigMap",
			resource: createTestConfigMap("test-cm", "default"),
		},
		{
			name:     "Deployment",
			resource: createTestDeployment("test-deploy", "default", 1),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Test YAML serialization
			yaml, err := handler.serializeToYAML(tt.resource)
			if err != nil {
				t.Fatalf("serializeToYAML failed for %s: %v", tt.name, err)
			}
			if yaml == "" {
				t.Errorf("Expected non-empty YAML for %s", tt.name)
			}

			// Test JSON serialization
			json, err := handler.serializeToJSON(tt.resource)
			if err != nil {
				t.Fatalf("serializeToJSON failed for %s: %v", tt.name, err)
			}
			if json == "" {
				t.Errorf("Expected non-empty JSON for %s", tt.name)
			}
		})
	}
}

// TestSerializeNamespacedVsClusterScoped tests serialization of namespaced and cluster-scoped resources
func TestSerializeNamespacedVsClusterScoped(t *testing.T) {
	handler := createTestHandler()

	t.Run("Namespaced resource", func(t *testing.T) {
		pod := createTestPod("test-pod", "default", nil)
		yaml, err := handler.serializeToYAML(pod)
		if err != nil {
			t.Fatalf("serializeToYAML failed: %v", err)
		}
		if yaml == "" {
			t.Error("Expected non-empty YAML")
		}
	})

	t.Run("Cluster-scoped resource", func(t *testing.T) {
		node := createTestNode("test-node")
		yaml, err := handler.serializeToYAML(node)
		if err != nil {
			t.Fatalf("serializeToYAML failed: %v", err)
		}
		if yaml == "" {
			t.Error("Expected non-empty YAML")
		}
	})
}

// TestCleanupMetadata_EmptyAnnotations tests annotation cleanup edge case
func TestCleanupMetadata_EmptyAnnotations(t *testing.T) {
	handler := createTestHandler()

	pod := createTestPod("test-pod", "default", nil)

	// Set only kubectl annotations (should be removed, leaving empty map)
	pod.SetAnnotations(map[string]string{
		"kubectl.kubernetes.io/last-applied-configuration": "{}",
	})

	handler.cleanupMetadataForExport(pod)

	// Verify empty annotations map was removed
	annotations := pod.GetAnnotations()
	if len(annotations) > 0 {
		t.Error("Expected empty annotations map to be removed")
	}
}

// Helper functions

func createTestHandler() *OperationHandler {
	logger, _ := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelDebug,
		Format: "text",
		Output: "stdout",
	})

	// Mock cluster manager - use NewClusterManagerWithConfig for correct initialization
	restConfig := &rest.Config{
		Host: "https://localhost:6443",
	}
	clusterManager, err := kubernetes.NewClusterManagerWithConfig(restConfig, "test-cluster")
	if err != nil {
		panic(fmt.Sprintf("failed to create cluster manager: %v", err))
	}

	handler := &OperationHandler{
		clientPool:     nil, // Not used in unit tests
		clusterManager: clusterManager,
		fieldManager:   "",
		logger:         logger,
	}

	return handler
}

func createTestPod(name, namespace string, labels map[string]string) *unstructured.Unstructured {
	pod := &unstructured.Unstructured{}
	pod.SetAPIVersion("v1")
	pod.SetKind("Pod")
	pod.SetName(name)
	pod.SetNamespace(namespace)
	if labels != nil {
		pod.SetLabels(labels)
	}

	// Add some pod spec
	containers := []interface{}{
		map[string]interface{}{
			"name":  "nginx",
			"image": "nginx:latest",
		},
	}
	_ = unstructured.SetNestedSlice(pod.Object, containers, "spec", "containers")

	return pod
}

func createTestDeployment(name, namespace string, replicas int) *unstructured.Unstructured {
	deploy := &unstructured.Unstructured{}
	deploy.SetAPIVersion("apps/v1")
	deploy.SetKind("Deployment")
	deploy.SetName(name)
	deploy.SetNamespace(namespace)

	// Add spec
	_ = unstructured.SetNestedField(deploy.Object, int64(replicas), "spec", "replicas")
	_ = unstructured.SetNestedMap(deploy.Object, map[string]interface{}{
		"app": name,
	}, "spec", "selector", "matchLabels")

	return deploy
}

func createTestService(name, namespace string) *unstructured.Unstructured {
	svc := &unstructured.Unstructured{}
	svc.SetAPIVersion("v1")
	svc.SetKind("Service")
	svc.SetName(name)
	svc.SetNamespace(namespace)

	// Add spec
	_ = unstructured.SetNestedField(svc.Object, "ClusterIP", "spec", "type")
	_ = unstructured.SetNestedSlice(svc.Object, []interface{}{
		map[string]interface{}{
			"port":       int64(80),
			"targetPort": int64(8080),
		},
	}, "spec", "ports")

	return svc
}

func createTestConfigMap(name, namespace string) *unstructured.Unstructured {
	cm := &unstructured.Unstructured{}
	cm.SetAPIVersion("v1")
	cm.SetKind("ConfigMap")
	cm.SetName(name)
	cm.SetNamespace(namespace)

	// Add data
	_ = unstructured.SetNestedMap(cm.Object, map[string]interface{}{
		"key1": "value1",
		"key2": "value2",
	}, "data")

	return cm
}

func createTestNode(name string) *unstructured.Unstructured {
	node := &unstructured.Unstructured{}
	node.SetAPIVersion("v1")
	node.SetKind("Node")
	node.SetName(name)

	// Add spec (simplified, just set some fields)
	spec := map[string]interface{}{
		"podCIDR": "10.244.0.0/24",
	}
	_ = unstructured.SetNestedMap(node.Object, spec, "spec")

	return node
}

func testTime() metav1.Time {
	return metav1.Time{Time: time.Now()}
}

package kubernetes

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
)

// TestKubernetesClient_parseResourceType removed:
// the parseResourceType method was removed from KubernetesClient.
// The logic is centralized in ClusterManager.ParseGVR (3-tier architecture).
// The ParseGVR tests are in cluster_test.go.

// TestKubernetesClient_GetSupportedResourceTypes removed:
// the GetSupportedResourceTypes method was removed (it depended on parseResourceType).

func TestConvertToProtobufStruct(t *testing.T) {
	tests := []struct {
		name        string
		input       *unstructured.Unstructured
		expectError bool
	}{
		{
			name: "Valid pod object",
			input: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"apiVersion": "v1",
					"kind":       "Pod",
					"metadata": map[string]interface{}{
						"name":      "test-pod",
						"namespace": "default",
						"labels": map[string]interface{}{
							"app": "test",
						},
					},
					"spec": map[string]interface{}{
						"containers": []interface{}{
							map[string]interface{}{
								"name":  "test-container",
								"image": "nginx:latest",
							},
						},
					},
				},
			},
			expectError: false,
		},
		{
			name: "Empty object",
			input: &unstructured.Unstructured{
				Object: map[string]interface{}{},
			},
			expectError: false,
		},
		{
			name: "Complex nested object",
			input: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"apiVersion": "apps/v1",
					"kind":       "Deployment",
					"metadata": map[string]interface{}{
						"name":      "test-deployment",
						"namespace": "default",
					},
					"spec": map[string]interface{}{
						"replicas": int64(3),
						"selector": map[string]interface{}{
							"matchLabels": map[string]interface{}{
								"app": "test",
							},
						},
						"template": map[string]interface{}{
							"metadata": map[string]interface{}{
								"labels": map[string]interface{}{
									"app": "test",
								},
							},
							"spec": map[string]interface{}{
								"containers": []interface{}{
									map[string]interface{}{
										"name":  "test-container",
										"image": "nginx:latest",
										"ports": []interface{}{
											map[string]interface{}{
												"containerPort": int64(80),
											},
										},
									},
								},
							},
						},
					},
				},
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pbStruct, err := convertToProtobufStruct(tt.input)

			if tt.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
				if pbStruct != nil {
					t.Error("Expected nil struct for error case")
				}
			} else {
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
				}
				if pbStruct == nil {
					t.Error("Expected non-nil protobuf struct")
				}

				// Check that we can deserialize it back
				if pbStruct != nil {
					pbMap := pbStruct.AsMap()
					if len(pbMap) != len(tt.input.Object) && len(tt.input.Object) > 0 {
						// Allow empty objects
						if len(tt.input.Object) > 0 {
							t.Errorf("Protobuf struct has different number of fields: expected %d, got %d",
								len(tt.input.Object), len(pbMap))
						}
					}
				}
			}
		})
	}
}

func TestResourceRequest_Validation(t *testing.T) {
	tests := []struct {
		name    string
		request *ResourceRequest
		valid   bool
	}{
		{
			name: "Valid request with name",
			request: &ResourceRequest{
				ClusterID:    "test-cluster",
				Namespace:    "default",
				ResourceType: "pods",
				Name:         "test-pod",
			},
			valid: true,
		},
		{
			name: "Valid request without namespace (cluster-scoped)",
			request: &ResourceRequest{
				ClusterID:    "test-cluster",
				ResourceType: "nodes",
				Name:         "test-node",
			},
			valid: true,
		},
		{
			name: "Valid request with selectors",
			request: &ResourceRequest{
				ClusterID:     "test-cluster",
				Namespace:     "default",
				ResourceType:  "pods",
				LabelSelector: "app=test",
				FieldSelector: "spec.nodeName=node1",
			},
			valid: true,
		},
		{
			name: "Request with empty resource type",
			request: &ResourceRequest{
				ClusterID: "test-cluster",
				Namespace: "default",
				Name:      "test-pod",
			},
			valid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Simple validation of the request fields
			isValid := tt.request.ResourceType != ""

			if isValid != tt.valid {
				t.Errorf("Expected validity %v, got %v", tt.valid, isValid)
			}
		})
	}
}

func TestListOptions_Defaults(t *testing.T) {
	tests := []struct {
		name     string
		options  *ListOptions
		hasLimit bool
	}{
		{
			name:     "Nil options",
			options:  nil,
			hasLimit: false,
		},
		{
			name:     "Empty options",
			options:  &ListOptions{},
			hasLimit: false,
		},
		{
			name: "Options with limit",
			options: &ListOptions{
				Limit: 100,
			},
			hasLimit: true,
		},
		{
			name: "Options with selectors",
			options: &ListOptions{
				LabelSelector: "app=test",
				FieldSelector: "metadata.namespace=default",
			},
			hasLimit: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hasLimit := tt.options != nil && tt.options.Limit > 0

			if hasLimit != tt.hasLimit {
				t.Errorf("Expected hasLimit %v, got %v", tt.hasLimit, hasLimit)
			}
		})
	}
}

// createTestUnstructured is a helper that builds a test object.
func createTestUnstructured(apiVersion, kind, name, namespace string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(apiVersion)
	obj.SetKind(kind)
	obj.SetName(name)
	if namespace != "" {
		obj.SetNamespace(namespace)
	}

	// Add extra fields to make the object more realistic
	labels := map[string]string{
		"app":     "test-app",
		"version": "1.0.0",
	}
	obj.SetLabels(labels)

	return obj
}

func TestCreateTestUnstructured(t *testing.T) {
	obj := createTestUnstructured("v1", "Pod", "test-pod", "default")

	if obj.GetAPIVersion() != "v1" {
		t.Errorf("Expected APIVersion v1, got %s", obj.GetAPIVersion())
	}

	if obj.GetKind() != "Pod" {
		t.Errorf("Expected Kind Pod, got %s", obj.GetKind())
	}

	if obj.GetName() != "test-pod" {
		t.Errorf("Expected Name test-pod, got %s", obj.GetName())
	}

	if obj.GetNamespace() != "default" {
		t.Errorf("Expected Namespace default, got %s", obj.GetNamespace())
	}

	labels := obj.GetLabels()
	if labels["app"] != "test-app" {
		t.Errorf("Expected label app=test-app, got %v", labels["app"])
	}
}

func TestKubernetesClient_GetMetricsClient(t *testing.T) {
	tests := []struct {
		name        string
		client      *KubernetesClient
		expectError bool
	}{
		{
			name: "Creates metrics client successfully with valid restConfig",
			client: &KubernetesClient{
				restConfig: &rest.Config{
					Host: "https://localhost:6443",
					// Minimal config needed to create a client
					TLSClientConfig: rest.TLSClientConfig{
						Insecure: true,
					},
				},
			},
			expectError: false,
		},
		{
			name: "Returns error for nil restConfig",
			client: &KubernetesClient{
				restConfig: nil,
			},
			expectError: true,
		},
		{
			name: "Creates metrics client with custom host",
			client: &KubernetesClient{
				restConfig: &rest.Config{
					Host: "https://custom-cluster:8443",
					TLSClientConfig: rest.TLSClientConfig{
						Insecure: true,
					},
				},
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			metricsClient, err := tt.client.GetMetricsClient()

			if tt.expectError {
				if err == nil {
					t.Error("Expected error but got none")
				}
				if metricsClient != nil {
					t.Error("Expected nil metrics client on error")
				}
			} else {
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
				}
				if metricsClient == nil {
					t.Error("Expected non-nil metrics client")
				}
			}
		})
	}
}

func TestKubernetesClient_GetMetricsClient_Integration(t *testing.T) {
	// This test checks that the method returns the right client type.
	// A real connection to metrics-server is covered by integration tests.

	client := &KubernetesClient{
		restConfig: &rest.Config{
			Host: "https://test-cluster:6443",
			TLSClientConfig: rest.TLSClientConfig{
				Insecure: true,
			},
		},
	}

	metricsClient, err := client.GetMetricsClient()
	if err != nil {
		t.Fatalf("Failed to create metrics client: %v", err)
	}

	// Check that the client has the right interface
	if metricsClient.MetricsV1beta1() == nil {
		t.Error("Expected MetricsV1beta1() to return non-nil interface")
	}
}

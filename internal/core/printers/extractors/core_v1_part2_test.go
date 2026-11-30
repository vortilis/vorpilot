// core_v1_part2_test.go contains tests for core/v1 extractors (part 2):
// Event, Endpoints, ServiceAccount, ReplicationController, ResourceQuota, PodTemplate, ComponentStatus
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Event Tests

func TestNewEventExtractor(t *testing.T) {
	e := NewEventExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 10)

	assert.Equal(t, "LAST SEEN", columns[0].Name)
	assert.Equal(t, "TYPE", columns[1].Name)
	assert.Equal(t, "REASON", columns[2].Name)
	assert.Equal(t, "OBJECT", columns[3].Name)
	assert.Equal(t, "MESSAGE", columns[4].Name)
	assert.Equal(t, int32(1), columns[5].Priority) // SUBOBJECT wide
}

func TestEventExtractor_Extract(t *testing.T) {
	e := NewEventExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pod-event.12345",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-5 * time.Minute).Format(time.RFC3339),
		},
		"type":           "Warning",
		"reason":         "BackOff",
		"message":        "Back-off restarting failed container",
		"count":          float64(5),
		"firstTimestamp": time.Now().Add(-1 * time.Hour).Format(time.RFC3339),
		"lastTimestamp":  time.Now().Add(-1 * time.Minute).Format(time.RFC3339),
		"involvedObject": map[string]any{
			"kind":      "Pod",
			"name":      "nginx-pod",
			"namespace": "default",
			"fieldPath": "spec.containers{nginx}",
		},
		"source": map[string]any{
			"component": "kubelet",
			"host":      "node-1",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 10)

	assert.NotEmpty(t, result.Cells[0])                                      // LAST SEEN
	assert.Equal(t, "Warning", result.Cells[1])                              // TYPE
	assert.Equal(t, "BackOff", result.Cells[2])                              // REASON
	assert.Equal(t, "Pod/nginx-pod", result.Cells[3])                        // OBJECT
	assert.Equal(t, "Back-off restarting failed container", result.Cells[4]) // MESSAGE
	assert.Equal(t, "spec.containers{nginx}", result.Cells[5])               // SUBOBJECT
	assert.Equal(t, "kubelet, node-1", result.Cells[6])                      // SOURCE
	assert.NotEmpty(t, result.Cells[7])                                      // FIRST SEEN
	assert.Equal(t, "5", result.Cells[8])                                    // COUNT
	assert.Equal(t, "pod-event.12345", result.Cells[9])                      // NAME
}

func TestEventExtractor_Extract_NormalEvent(t *testing.T) {
	e := NewEventExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "deployment-event.67890",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"type":    "Normal",
		"reason":  "ScalingReplicaSet",
		"message": "Scaled up replica set nginx-abc123 to 3",
		"involvedObject": map[string]any{
			"kind": "Deployment",
			"name": "nginx",
		},
		"source": map[string]any{
			"component": "deployment-controller",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Normal", result.Cells[1])
	assert.Equal(t, "ScalingReplicaSet", result.Cells[2])
	assert.Equal(t, "Deployment/nginx", result.Cells[3])
	assert.Equal(t, "deployment-controller", result.Cells[6]) // No host
	assert.Equal(t, "1", result.Cells[8])                     // Default count
}

// Endpoints Tests

func TestNewEndpointsExtractor(t *testing.T) {
	e := NewEndpointsExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "ENDPOINTS", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestEndpointsExtractor_Extract(t *testing.T) {
	e := NewEndpointsExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-service",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"subsets": []any{
			map[string]any{
				"addresses": []any{
					map[string]any{"ip": "10.0.0.1"},
					map[string]any{"ip": "10.0.0.2"},
				},
				"ports": []any{
					map[string]any{"port": float64(80)},
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "my-service", result.Cells[0])
	assert.Equal(t, "10.0.0.1:80,10.0.0.2:80", result.Cells[1])
}

func TestEndpointsExtractor_Extract_Many(t *testing.T) {
	e := NewEndpointsExtractor()

	// Create more than 3 endpoints
	addresses := make([]any, 10)
	for i := 0; i < 10; i++ {
		addresses[i] = map[string]any{"ip": "10.0.0." + string(rune('1'+i))}
	}

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "big-service",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"subsets": []any{
			map[string]any{
				"addresses": addresses,
				"ports": []any{
					map[string]any{"port": float64(80)},
				},
			},
		},
	}

	result := e.Extract(obj)

	// Should show 3 + "N more..."
	assert.Contains(t, result.Cells[1], "+ 7 more...")
}

func TestEndpointsExtractor_Extract_Empty(t *testing.T) {
	e := NewEndpointsExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty-endpoints",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[1])
}

// ServiceAccount Tests

func TestNewServiceAccountExtractor(t *testing.T) {
	e := NewServiceAccountExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "SECRETS", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestServiceAccountExtractor_Extract(t *testing.T) {
	e := NewServiceAccountExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-sa",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"secrets": []any{
			map[string]any{"name": "my-sa-token-abc"},
			map[string]any{"name": "my-sa-token-def"},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "my-sa", result.Cells[0])
	assert.Equal(t, "2", result.Cells[1])
}

func TestServiceAccountExtractor_Extract_NoSecrets(t *testing.T) {
	e := NewServiceAccountExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "default",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "0", result.Cells[1])
}

// ReplicationController Tests

func TestNewReplicationControllerExtractor(t *testing.T) {
	e := NewReplicationControllerExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 8)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "DESIRED", columns[1].Name)
	assert.Equal(t, "CURRENT", columns[2].Name)
	assert.Equal(t, "READY", columns[3].Name)
	assert.Equal(t, "AGE", columns[4].Name)
}

func TestReplicationControllerExtractor_Extract(t *testing.T) {
	e := NewReplicationControllerExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "nginx-rc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(3),
			"selector": map[string]any{
				"app": "nginx",
			},
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "nginx",
							"image": "nginx:1.19",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"replicas":      float64(3),
			"readyReplicas": float64(2),
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 8)

	assert.Equal(t, "nginx-rc", result.Cells[0])
	assert.Equal(t, "3", result.Cells[1])          // DESIRED
	assert.Equal(t, "3", result.Cells[2])          // CURRENT
	assert.Equal(t, "2", result.Cells[3])          // READY
	assert.Equal(t, "nginx", result.Cells[5])      // CONTAINERS
	assert.Equal(t, "nginx:1.19", result.Cells[6]) // IMAGES
	assert.Equal(t, "app=nginx", result.Cells[7])  // SELECTOR
}

// ResourceQuota Tests

func TestNewResourceQuotaExtractor(t *testing.T) {
	e := NewResourceQuotaExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "AGE", columns[1].Name)
	assert.Equal(t, "REQUEST", columns[2].Name)
	assert.Equal(t, "LIMIT", columns[3].Name)
}

func TestResourceQuotaExtractor_Extract(t *testing.T) {
	e := NewResourceQuotaExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "compute-quota",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"hard": map[string]any{
				"requests.cpu":    "4",
				"requests.memory": "8Gi",
				"limits.cpu":      "8",
				"limits.memory":   "16Gi",
			},
			"used": map[string]any{
				"requests.cpu":    "2",
				"requests.memory": "4Gi",
				"limits.cpu":      "4",
				"limits.memory":   "8Gi",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "compute-quota", result.Cells[0])
	assert.Contains(t, result.Cells[2], "requests.cpu") // REQUEST
	assert.Contains(t, result.Cells[3], "limits.cpu")   // LIMIT
}

// PodTemplate Tests

func TestNewPodTemplateExtractor(t *testing.T) {
	e := NewPodTemplateExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "CONTAINERS", columns[1].Name)
	assert.Equal(t, "IMAGES", columns[2].Name)
	assert.Equal(t, "POD-LABELS", columns[3].Name)
}

func TestPodTemplateExtractor_Extract(t *testing.T) {
	e := NewPodTemplateExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-template",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"template": map[string]any{
			"metadata": map[string]any{
				"labels": map[string]any{
					"app":  "nginx",
					"tier": "frontend",
				},
			},
			"spec": map[string]any{
				"containers": []any{
					map[string]any{
						"name":  "nginx",
						"image": "nginx:1.19",
					},
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "my-template", result.Cells[0])
	assert.Equal(t, "nginx", result.Cells[1])
	assert.Equal(t, "nginx:1.19", result.Cells[2])
	assert.Equal(t, "app=nginx,tier=frontend", result.Cells[3])
}

// ComponentStatus Tests

func TestNewComponentStatusExtractor(t *testing.T) {
	e := NewComponentStatusExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "STATUS", columns[1].Name)
	assert.Equal(t, "MESSAGE", columns[2].Name)
	assert.Equal(t, "ERROR", columns[3].Name)
}

func TestComponentStatusExtractor_Extract_Healthy(t *testing.T) {
	e := NewComponentStatusExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name": "scheduler",
		},
		"conditions": []any{
			map[string]any{
				"type":    "Healthy",
				"status":  "True",
				"message": "ok",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "scheduler", result.Cells[0])
	assert.Equal(t, "Healthy", result.Cells[1])
	assert.Equal(t, "ok", result.Cells[2])
	assert.Equal(t, "<none>", result.Cells[3])
}

func TestComponentStatusExtractor_Extract_Unhealthy(t *testing.T) {
	e := NewComponentStatusExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name": "etcd-0",
		},
		"conditions": []any{
			map[string]any{
				"type":    "Healthy",
				"status":  "False",
				"message": "connection refused",
				"error":   "connection to etcd-0:2379 failed",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "etcd-0", result.Cells[0])
	assert.Equal(t, "Unhealthy", result.Cells[1])
	assert.Equal(t, "connection refused", result.Cells[2])
	assert.Equal(t, "connection to etcd-0:2379 failed", result.Cells[3])
}

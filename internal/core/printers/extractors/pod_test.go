package extractors

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewPodExtractor(t *testing.T) {
	e := NewPodExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 15)

	// Verify default columns (priority 0)
	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, int32(0), columns[0].Priority)
	assert.Equal(t, "READY", columns[1].Name)
	assert.Equal(t, int32(0), columns[1].Priority)
	assert.Equal(t, "STATUS", columns[2].Name)
	assert.Equal(t, int32(0), columns[2].Priority)
	assert.Equal(t, "RESTARTS", columns[3].Name)
	assert.Equal(t, int32(0), columns[3].Priority)
	assert.Equal(t, "AGE", columns[4].Name)
	assert.Equal(t, int32(0), columns[4].Priority)

	// Verify wide columns (priority 1)
	assert.Equal(t, "IP", columns[5].Name)
	assert.Equal(t, int32(1), columns[5].Priority)
	assert.Equal(t, "NODE", columns[6].Name)
	assert.Equal(t, int32(1), columns[6].Priority)
	assert.Equal(t, "CPU", columns[9].Name)
	assert.Equal(t, int32(1), columns[9].Priority)
	assert.Equal(t, "MEM", columns[10].Name)
	assert.Equal(t, int32(1), columns[10].Priority)

	// Verify resource columns (priority 2)
	assert.Equal(t, "CPU_REQ", columns[11].Name)
	assert.Equal(t, int32(2), columns[11].Priority)
}

func TestPodExtractor_Extract_RunningPod(t *testing.T) {
	e := NewPodExtractor()
	now := time.Now()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "nginx-pod",
			"namespace":         "default",
			"creationTimestamp": now.Add(-1 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"nodeName": "node-1",
			"containers": []any{
				map[string]any{
					"name":  "nginx",
					"image": "nginx:1.19",
					"resources": map[string]any{
						"requests": map[string]any{
							"cpu":    "100m",
							"memory": "128Mi",
						},
						"limits": map[string]any{
							"cpu":    "500m",
							"memory": "512Mi",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"podIP": "10.0.0.5",
			"containerStatuses": []any{
				map[string]any{
					"name":         "nginx",
					"ready":        true,
					"restartCount": float64(0),
					"state": map[string]any{
						"running": map[string]any{
							"startedAt": now.Add(-30 * time.Minute).Format(time.RFC3339),
						},
					},
				},
			},
		},
		"_scout_metrics": map[string]any{
			"cpu":    "50m",
			"memory": "64Mi",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 15)

	// NAME
	assert.Equal(t, "nginx-pod", result.Cells[0])

	// READY
	assert.Equal(t, "1/1", result.Cells[1])

	// STATUS
	assert.Equal(t, "Running", result.Cells[2])

	// RESTARTS
	assert.Equal(t, "0", result.Cells[3])

	// AGE - just check it's not empty
	assert.NotEmpty(t, result.Cells[4])

	// IP
	assert.Equal(t, "10.0.0.5", result.Cells[5])

	// NODE
	assert.Equal(t, "node-1", result.Cells[6])

	// NOMINATED NODE
	assert.Equal(t, "<none>", result.Cells[7])

	// READINESS GATES
	assert.Equal(t, "<none>", result.Cells[8])

	// CPU (Scout metrics)
	assert.Equal(t, "50m", result.Cells[9])

	// MEM (Scout metrics)
	assert.Equal(t, "64Mi", result.Cells[10])

	// CPU_REQ
	assert.Equal(t, "100m", result.Cells[11])

	// CPU_LIM
	assert.Equal(t, "500m", result.Cells[12])

	// MEM_REQ
	assert.Equal(t, "128Mi", result.Cells[13])

	// MEM_LIM
	assert.Equal(t, "512Mi", result.Cells[14])

	// No custom resources
	assert.Empty(t, result.CustomResources)
}

func TestPodExtractor_Extract_PendingPod(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pending-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Pending",
			"conditions": []any{
				map[string]any{
					"type":   "PodScheduled",
					"status": "False",
					"reason": "Unschedulable",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "pending-pod", result.Cells[0])
	assert.Equal(t, "0/1", result.Cells[1]) // 0 ready / 1 container from spec
	assert.Equal(t, "Unschedulable", result.Cells[2])
	assert.Equal(t, "<none>", result.Cells[5]) // No IP
	assert.Equal(t, "<none>", result.Cells[6]) // No node
}

func TestPodExtractor_Extract_CrashLoopBackOff(t *testing.T) {
	e := NewPodExtractor()
	now := time.Now()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "crashloop-pod",
			"creationTimestamp": now.Add(-2 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"nodeName": "node-2",
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"podIP": "10.0.0.10",
			"containerStatuses": []any{
				map[string]any{
					"name":         "app",
					"ready":        false,
					"restartCount": float64(5),
					"state": map[string]any{
						"waiting": map[string]any{
							"reason":  "CrashLoopBackOff",
							"message": "Back-off 5m0s restarting failed container",
						},
					},
					"lastState": map[string]any{
						"terminated": map[string]any{
							"exitCode":   float64(1),
							"reason":     "Error",
							"finishedAt": now.Add(-5 * time.Minute).Format(time.RFC3339),
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "crashloop-pod", result.Cells[0])
	assert.Equal(t, "0/1", result.Cells[1])
	assert.Equal(t, "CrashLoopBackOff", result.Cells[2])
	// RESTARTS should show count with time
	assert.True(t, strings.HasPrefix(result.Cells[3], "5"))
}

func TestPodExtractor_Extract_Terminating(t *testing.T) {
	e := NewPodExtractor()
	now := time.Now()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "terminating-pod",
			"creationTimestamp": now.Add(-1 * time.Hour).Format(time.RFC3339),
			"deletionTimestamp": now.Format(time.RFC3339),
		},
		"spec": map[string]any{
			"nodeName": "node-1",
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"containerStatuses": []any{
				map[string]any{
					"name":  "app",
					"ready": true,
					"state": map[string]any{
						"running": map[string]any{},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "terminating-pod", result.Cells[0])
	assert.Equal(t, "Terminating", result.Cells[2])
}

func TestPodExtractor_Extract_InitContainer(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "init-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"initContainers": []any{
				map[string]any{"name": "init-1"},
				map[string]any{"name": "init-2"},
			},
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Pending",
			"initContainerStatuses": []any{
				map[string]any{
					"name":  "init-1",
					"ready": true,
					"state": map[string]any{
						"terminated": map[string]any{
							"exitCode": float64(0),
						},
					},
				},
				map[string]any{
					"name":  "init-2",
					"ready": false,
					"state": map[string]any{
						"waiting": map[string]any{
							"reason": "PodInitializing",
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "init-pod", result.Cells[0])
	assert.Equal(t, "Init:PodInitializing", result.Cells[2])
}

func TestPodExtractor_Extract_CustomResources(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "gpu-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"nodeName": "gpu-node",
			"containers": []any{
				map[string]any{
					"name":  "trainer",
					"image": "pytorch:latest",
					"resources": map[string]any{
						"requests": map[string]any{
							"cpu":            "1",
							"memory":         "4Gi",
							"nvidia.com/gpu": "2",
							"amd.com/gpu":    "1",
						},
						"limits": map[string]any{
							"cpu":            "2",
							"memory":         "8Gi",
							"nvidia.com/gpu": "2",
							"amd.com/gpu":    "1",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"containerStatuses": []any{
				map[string]any{
					"name":  "trainer",
					"ready": true,
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "gpu-pod", result.Cells[0])
	assert.Equal(t, "1/1", result.Cells[1])

	// Check custom resources
	require.NotEmpty(t, result.CustomResources)
	assert.Equal(t, "2", result.CustomResources["nvidia.com/gpu_req"])
	assert.Equal(t, "2", result.CustomResources["nvidia.com/gpu_lim"])
	assert.Equal(t, "1", result.CustomResources["amd.com/gpu_req"])
	assert.Equal(t, "1", result.CustomResources["amd.com/gpu_lim"])

	// Standard resources should NOT be in CustomResources
	assert.NotContains(t, result.CustomResources, "cpu_req")
	assert.NotContains(t, result.CustomResources, "memory_req")
}

func TestPodExtractor_Extract_MultiContainer(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "multi-container-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"nodeName": "node-1",
			"containers": []any{
				map[string]any{
					"name": "app",
					"resources": map[string]any{
						"requests": map[string]any{"cpu": "100m", "memory": "128Mi"},
						"limits":   map[string]any{"cpu": "200m", "memory": "256Mi"},
					},
				},
				map[string]any{
					"name": "sidecar",
					"resources": map[string]any{
						"requests": map[string]any{"cpu": "50m", "memory": "64Mi"},
						"limits":   map[string]any{"cpu": "100m", "memory": "128Mi"},
					},
				},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"containerStatuses": []any{
				map[string]any{"name": "app", "ready": true},
				map[string]any{"name": "sidecar", "ready": true},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "2/2", result.Cells[1])

	// Resources should be summed across containers
	assert.Equal(t, "150m", result.Cells[11])  // CPU_REQ: 100m + 50m
	assert.Equal(t, "300m", result.Cells[12])  // CPU_LIM: 200m + 100m
	assert.Equal(t, "192Mi", result.Cells[13]) // MEM_REQ: 128Mi + 64Mi
	assert.Equal(t, "384Mi", result.Cells[14]) // MEM_LIM: 256Mi + 128Mi
}

func TestPodExtractor_Extract_ReadinessGates(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "gate-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"readinessGates": []any{
				map[string]any{"conditionType": "www.example.com/feature-1"},
				map[string]any{"conditionType": "www.example.com/feature-2"},
			},
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"conditions": []any{
				map[string]any{
					"type":   "www.example.com/feature-1",
					"status": "True",
				},
				map[string]any{
					"type":   "www.example.com/feature-2",
					"status": "False",
				},
			},
			"containerStatuses": []any{
				map[string]any{"name": "app", "ready": true},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "1/2", result.Cells[8])
}

func TestPodExtractor_Extract_MissingMetrics(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "no-metrics-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"containerStatuses": []any{
				map[string]any{"name": "app", "ready": true},
			},
		},
		// No _scout_metrics
	}

	result := e.Extract(obj)

	// Metrics should show <unknown>
	assert.Equal(t, "<unknown>", result.Cells[9])  // CPU
	assert.Equal(t, "<unknown>", result.Cells[10]) // MEM
}

func TestPodExtractor_Extract_EmptyObject(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 15)

	assert.Equal(t, "<unknown>", result.Cells[0]) // NAME
	assert.Equal(t, "0/0", result.Cells[1])       // READY
	assert.Equal(t, "<unknown>", result.Cells[2]) // STATUS
	assert.Equal(t, "0", result.Cells[3])         // RESTARTS
}

func TestIsStandardResource(t *testing.T) {
	tests := []struct {
		name     string
		resource string
		expected bool
	}{
		{"cpu is standard", "cpu", true},
		{"memory is standard", "memory", true},
		{"ephemeral-storage is standard", "ephemeral-storage", true},
		{"hugepages-2Mi is standard", "hugepages-2Mi", true},
		{"hugepages-1Gi is standard", "hugepages-1Gi", true},
		{"nvidia.com/gpu is not standard", "nvidia.com/gpu", false},
		{"amd.com/gpu is not standard", "amd.com/gpu", false},
		{"custom/resource is not standard", "custom/resource", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isStandardResource(tt.resource)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestPodExtractor_Extract_SignalTerminated(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "killed-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Failed",
			"containerStatuses": []any{
				map[string]any{
					"name":  "app",
					"ready": false,
					"state": map[string]any{
						"terminated": map[string]any{
							"signal":   float64(9),
							"exitCode": float64(137),
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	// Signal should take precedence
	assert.Equal(t, "Signal:9", result.Cells[2])
}

func TestPodExtractor_Extract_ExitCode(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "exited-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Failed",
			"containerStatuses": []any{
				map[string]any{
					"name":  "app",
					"ready": false,
					"state": map[string]any{
						"terminated": map[string]any{
							"exitCode": float64(1),
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "ExitCode:1", result.Cells[2])
}

// TestPodExtractor_Extract_RestartCountTypes tests that restartCount is correctly
// extracted regardless of the numeric type (float64, int64, int, int32).
// This is important because JSON unmarshal produces float64, but other data sources
// (like protobuf or direct struct conversion) may produce integer types.
func TestPodExtractor_Extract_RestartCountTypes(t *testing.T) {
	tests := []struct {
		name         string
		restartCount any
		expected     string
	}{
		{"float64", float64(5), "5"},
		{"int64", int64(5), "5"},
		{"int", int(5), "5"},
		{"int32", int32(5), "5"},
		{"zero float64", float64(0), "0"},
		{"zero int", int(0), "0"},
		{"nil", nil, "0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := NewPodExtractor()

			obj := map[string]any{
				"metadata": map[string]any{
					"name":              "test-pod",
					"creationTimestamp": time.Now().Format(time.RFC3339),
				},
				"spec": map[string]any{
					"containers": []any{
						map[string]any{"name": "app"},
					},
				},
				"status": map[string]any{
					"phase": "Running",
					"containerStatuses": []any{
						map[string]any{
							"name":         "app",
							"ready":        true,
							"restartCount": tt.restartCount,
							"state": map[string]any{
								"running": map[string]any{},
							},
						},
					},
				},
			}

			result := e.Extract(obj)

			// RESTARTS is at index 3
			assert.Equal(t, tt.expected, result.Cells[3], "restartCount type: %T", tt.restartCount)
		})
	}
}

func TestPodExtractor_Extract_StructuredData(t *testing.T) {
	e := NewPodExtractor()
	now := time.Now()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "test-pod",
			"creationTimestamp": now.Format(time.RFC3339),
			"labels": map[string]any{
				"app":  "nginx",
				"tier": "frontend",
			},
		},
		"spec": map[string]any{
			"nodeName": "worker-node-1",
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"podIP": "10.0.0.5",
			"containerStatuses": []any{
				map[string]any{
					"name":  "app",
					"ready": true,
				},
			},
		},
	}

	result := e.Extract(obj)

	// Verify StructuredData is populated
	require.NotNil(t, result.StructuredData)

	// Verify labels (now map[string]any for structpb compatibility)
	labels, ok := result.StructuredData["labels"].(map[string]any)
	require.True(t, ok, "structured_data should have labels")
	assert.Equal(t, "nginx", labels["app"])
	assert.Equal(t, "frontend", labels["tier"])

	// Verify status (full object)
	status, ok := result.StructuredData["status"].(map[string]any)
	require.True(t, ok, "structured_data should have status")
	assert.Equal(t, "Running", status["phase"])
	assert.Equal(t, "10.0.0.5", status["podIP"])

	// Verify nodeName
	nodeName, ok := result.StructuredData["nodeName"].(string)
	assert.True(t, ok, "structured_data should have nodeName")
	assert.Equal(t, "worker-node-1", nodeName)

	// Verify CreationTimestamp
	assert.False(t, result.CreationTimestamp.IsZero())
	assert.Equal(t, now.UTC().Truncate(time.Second), result.CreationTimestamp.UTC().Truncate(time.Second))

	// Verify creationTimestamp in structured_data
	_, hasCreationTS := result.StructuredData["creationTimestamp"]
	assert.True(t, hasCreationTS, "structured_data should have creationTimestamp")
}

func TestPodExtractor_Extract_StructuredData_NoLabels(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "no-labels-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"nodeName": "worker-node-1",
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Running",
		},
	}

	result := e.Extract(obj)

	// StructuredData should still be populated (with status + creationTimestamp)
	require.NotNil(t, result.StructuredData)

	// No labels key
	_, hasLabels := result.StructuredData["labels"]
	assert.False(t, hasLabels)

	// But status should be present
	_, hasStatus := result.StructuredData["status"]
	assert.True(t, hasStatus)

	// nodeName should be present even without labels
	nodeName, ok := result.StructuredData["nodeName"].(string)
	assert.True(t, ok, "structured_data should have nodeName")
	assert.Equal(t, "worker-node-1", nodeName)

	// creationTimestamp should be present
	_, hasCreationTS := result.StructuredData["creationTimestamp"]
	assert.True(t, hasCreationTS, "structured_data should have creationTimestamp")
}

func TestPodExtractor_Extract_StructuredData_DeletionTimestamp(t *testing.T) {
	e := NewPodExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "terminating-pod",
			"creationTimestamp": "2024-01-15T10:30:00Z",
			"deletionTimestamp": "2024-01-15T11:00:00Z",
			"labels": map[string]any{
				"app": "nginx",
			},
		},
		"spec": map[string]any{
			"nodeName": "worker-node-1",
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Running",
		},
	}

	result := e.Extract(obj)

	require.NotNil(t, result.StructuredData)

	// Verify both timestamps in structured_data
	creationTS, ok := result.StructuredData["creationTimestamp"].(string)
	assert.True(t, ok, "structured_data should have creationTimestamp")
	assert.Equal(t, "2024-01-15T10:30:00Z", creationTS)

	deletionTS, ok := result.StructuredData["deletionTimestamp"].(string)
	assert.True(t, ok, "structured_data should have deletionTimestamp")
	assert.Equal(t, "2024-01-15T11:00:00Z", deletionTS)

	// Labels, status, and nodeName should still be present
	_, hasLabels := result.StructuredData["labels"]
	assert.True(t, hasLabels)
	_, hasStatus := result.StructuredData["status"]
	assert.True(t, hasStatus)
	nodeName, ok := result.StructuredData["nodeName"].(string)
	assert.True(t, ok, "structured_data should have nodeName")
	assert.Equal(t, "worker-node-1", nodeName)
}

func TestPodExtractor_Extract_StructuredData_NodeName_Absent(t *testing.T) {
	e := NewPodExtractor()

	// Pending pod without spec.nodeName (not yet scheduled)
	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pending-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Pending",
		},
	}

	result := e.Extract(obj)

	require.NotNil(t, result.StructuredData)

	// nodeName should NOT be present for unscheduled pods
	_, hasNodeName := result.StructuredData["nodeName"]
	assert.False(t, hasNodeName, "structured_data should not have nodeName for pending pod")

	// status should still be present
	_, hasStatus := result.StructuredData["status"]
	assert.True(t, hasStatus)
}

func TestPodExtractor_Extract_StructuredData_NodeName_Empty(t *testing.T) {
	e := NewPodExtractor()

	// Pod with explicitly empty nodeName
	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty-node-pod",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"nodeName": "",
			"containers": []any{
				map[string]any{"name": "app"},
			},
		},
		"status": map[string]any{
			"phase": "Pending",
		},
	}

	result := e.Extract(obj)

	require.NotNil(t, result.StructuredData)

	// nodeName should NOT be present when empty string
	_, hasNodeName := result.StructuredData["nodeName"]
	assert.False(t, hasNodeName, "structured_data should not have nodeName when empty")
}

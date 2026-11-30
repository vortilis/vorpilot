package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewNodeExtractor(t *testing.T) {
	e := NewNodeExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 10)

	// Verify default columns (priority 0)
	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, int32(0), columns[0].Priority)
	assert.Equal(t, "STATUS", columns[1].Name)
	assert.Equal(t, "ROLES", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
	assert.Equal(t, "VERSION", columns[4].Name)

	// Verify wide columns (priority 1)
	assert.Equal(t, "INTERNAL-IP", columns[5].Name)
	assert.Equal(t, int32(1), columns[5].Priority)
	assert.Equal(t, "EXTERNAL-IP", columns[6].Name)
	assert.Equal(t, "OS-IMAGE", columns[7].Name)
	assert.Equal(t, "KERNEL-VERSION", columns[8].Name)
	assert.Equal(t, "CONTAINER-RUNTIME", columns[9].Name)
}

func TestNodeExtractor_Extract_ReadyNode(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "node-1",
			"creationTimestamp": time.Now().Add(-7 * 24 * time.Hour).Format(time.RFC3339),
			"labels": map[string]any{
				"kubernetes.io/hostname":         "node-1",
				"node-role.kubernetes.io/worker": "",
			},
		},
		"spec": map[string]any{},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
				map[string]any{
					"type":   "MemoryPressure",
					"status": "False",
				},
				map[string]any{
					"type":   "DiskPressure",
					"status": "False",
				},
			},
			"addresses": []any{
				map[string]any{
					"type":    "InternalIP",
					"address": "192.168.1.10",
				},
				map[string]any{
					"type":    "ExternalIP",
					"address": "203.0.113.10",
				},
				map[string]any{
					"type":    "Hostname",
					"address": "node-1",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion":          "v1.28.0",
				"osImage":                 "Ubuntu 22.04.3 LTS",
				"kernelVersion":           "5.15.0-86-generic",
				"containerRuntimeVersion": "containerd://1.7.0",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 10)

	assert.Equal(t, "node-1", result.Cells[0])             // NAME
	assert.Equal(t, "Ready", result.Cells[1])              // STATUS
	assert.Equal(t, "worker", result.Cells[2])             // ROLES
	assert.NotEmpty(t, result.Cells[3])                    // AGE
	assert.Equal(t, "v1.28.0", result.Cells[4])            // VERSION
	assert.Equal(t, "192.168.1.10", result.Cells[5])       // INTERNAL-IP
	assert.Equal(t, "203.0.113.10", result.Cells[6])       // EXTERNAL-IP
	assert.Equal(t, "Ubuntu 22.04.3 LTS", result.Cells[7]) // OS-IMAGE
	assert.Equal(t, "5.15.0-86-generic", result.Cells[8])  // KERNEL-VERSION
	assert.Equal(t, "containerd://1.7.0", result.Cells[9]) // CONTAINER-RUNTIME
}

func TestNodeExtractor_Extract_ControlPlane(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "control-plane-1",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"labels": map[string]any{
				"node-role.kubernetes.io/control-plane": "",
				"node-role.kubernetes.io/master":        "", // Legacy label
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "control-plane-1", result.Cells[0])
	assert.Equal(t, "Ready", result.Cells[1])
	assert.Equal(t, "control-plane,master", result.Cells[2]) // Sorted
}

func TestNodeExtractor_Extract_NotReady(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "unhealthy-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "False",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "NotReady", result.Cells[1])
}

func TestNodeExtractor_Extract_WithPressure(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pressure-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
				map[string]any{
					"type":   "MemoryPressure",
					"status": "True",
				},
				map[string]any{
					"type":   "DiskPressure",
					"status": "True",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Ready,MemoryPressure,DiskPressure", result.Cells[1])
}

func TestNodeExtractor_Extract_SchedulingDisabled(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "cordoned-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"unschedulable": true,
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Ready,SchedulingDisabled", result.Cells[1])
}

func TestNodeExtractor_Extract_MultipleRoles(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "multi-role-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"labels": map[string]any{
				"node-role.kubernetes.io/etcd":          "",
				"node-role.kubernetes.io/control-plane": "",
				"node-role.kubernetes.io/worker":        "",
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "control-plane,etcd,worker", result.Cells[2]) // Sorted alphabetically
}

func TestNodeExtractor_Extract_NoRoles(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "no-role-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"labels": map[string]any{
				"kubernetes.io/hostname": "no-role-node",
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[2])
}

func TestNodeExtractor_Extract_NoExternalIP(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "internal-only-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
			},
			"addresses": []any{
				map[string]any{
					"type":    "InternalIP",
					"address": "10.0.0.5",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "10.0.0.5", result.Cells[5])
	assert.Equal(t, "<none>", result.Cells[6])
}

func TestNodeExtractor_Extract_EmptyObject(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 10)

	assert.Equal(t, "<unknown>", result.Cells[0]) // NAME
	assert.Equal(t, "<unknown>", result.Cells[1]) // STATUS
	assert.Equal(t, "<none>", result.Cells[2])    // ROLES
	assert.Equal(t, "<unknown>", result.Cells[4]) // VERSION
	assert.Equal(t, "<none>", result.Cells[5])    // INTERNAL-IP
}

func TestNodeExtractor_Extract_NetworkUnavailable(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "network-issue-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
				map[string]any{
					"type":   "NetworkUnavailable",
					"status": "True",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Ready,NetworkUnavailable", result.Cells[1])
}

func TestNodeExtractor_Extract_StructuredData(t *testing.T) {
	e := NewNodeExtractor()
	now := time.Now()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "node-1",
			"creationTimestamp": now.Format(time.RFC3339),
			"labels": map[string]any{
				"kubernetes.io/hostname":         "node-1",
				"node-role.kubernetes.io/worker": "",
			},
		},
		"spec": map[string]any{
			"taints": []any{
				map[string]any{
					"key":    "node.kubernetes.io/unschedulable",
					"effect": "NoSchedule",
				},
				map[string]any{
					"key":    "dedicated",
					"value":  "gpu",
					"effect": "NoSchedule",
				},
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	// Verify StructuredData is populated
	require.NotNil(t, result.StructuredData)

	// Verify labels (now map[string]any for structpb compatibility)
	labels, ok := result.StructuredData["labels"].(map[string]any)
	require.True(t, ok, "structured_data should have labels")
	assert.Equal(t, "node-1", labels["kubernetes.io/hostname"])

	// Verify taints
	taints, ok := result.StructuredData["taints"].([]any)
	require.True(t, ok, "structured_data should have taints")
	assert.Len(t, taints, 2)

	// Verify CreationTimestamp
	assert.False(t, result.CreationTimestamp.IsZero())

	// Verify creationTimestamp in structured_data
	_, hasCreationTS := result.StructuredData["creationTimestamp"]
	assert.True(t, hasCreationTS, "structured_data should have creationTimestamp")
}

func TestNodeExtractor_Extract_StructuredData_NoTaints(t *testing.T) {
	e := NewNodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "clean-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"labels": map[string]any{
				"app": "test",
			},
		},
		"spec": map[string]any{},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Ready",
					"status": "True",
				},
			},
			"nodeInfo": map[string]any{
				"kubeletVersion": "v1.28.0",
			},
		},
	}

	result := e.Extract(obj)

	// StructuredData should be populated (with labels)
	require.NotNil(t, result.StructuredData)

	// Labels should be present
	_, hasLabels := result.StructuredData["labels"]
	assert.True(t, hasLabels)

	// Taints should NOT be present
	_, hasTaints := result.StructuredData["taints"]
	assert.False(t, hasTaints)

	// creationTimestamp should be present
	_, hasCreationTS := result.StructuredData["creationTimestamp"]
	assert.True(t, hasCreationTS, "structured_data should have creationTimestamp")
}

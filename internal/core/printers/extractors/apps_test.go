// apps_test.go contains tests for apps/ extractors:
// StatefulSet, DaemonSet, ControllerRevision
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// StatefulSet Tests

func TestNewStatefulSetExtractor(t *testing.T) {
	e := NewStatefulSetExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 5)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "READY", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
	assert.Equal(t, "CONTAINERS", columns[3].Name)
	assert.Equal(t, "IMAGES", columns[4].Name)

	// Wide columns have priority > 0
	assert.Equal(t, int32(0), columns[0].Priority)
	assert.Equal(t, int32(0), columns[1].Priority)
	assert.Equal(t, int32(0), columns[2].Priority)
	assert.Equal(t, int32(1), columns[3].Priority)
	assert.Equal(t, int32(1), columns[4].Priority)
}

func TestStatefulSetExtractor_Extract(t *testing.T) {
	e := NewStatefulSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "mysql",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-24 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(3),
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "mysql",
							"image": "mysql:8.0",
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
	require.Len(t, result.Cells, 5)

	assert.Equal(t, "mysql", result.Cells[0])     // NAME
	assert.Equal(t, "2/3", result.Cells[1])       // READY
	assert.NotEmpty(t, result.Cells[2])           // AGE
	assert.Equal(t, "mysql", result.Cells[3])     // CONTAINERS
	assert.Equal(t, "mysql:8.0", result.Cells[4]) // IMAGES
}

func TestStatefulSetExtractor_Extract_AllReady(t *testing.T) {
	e := NewStatefulSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "redis",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(3),
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "redis",
							"image": "redis:7",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"replicas":      float64(3),
			"readyReplicas": float64(3),
		},
	}

	result := e.Extract(obj)
	assert.Equal(t, "3/3", result.Cells[1]) // All ready
}

func TestStatefulSetExtractor_Extract_NoStatus(t *testing.T) {
	e := NewStatefulSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "new-sts",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"replicas": float64(2),
		},
	}

	result := e.Extract(obj)
	assert.Equal(t, "0/2", result.Cells[1]) // No ready replicas
}

// DaemonSet Tests

func TestNewDaemonSetExtractor(t *testing.T) {
	e := NewDaemonSetExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 11)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "DESIRED", columns[1].Name)
	assert.Equal(t, "CURRENT", columns[2].Name)
	assert.Equal(t, "READY", columns[3].Name)
	assert.Equal(t, "UP-TO-DATE", columns[4].Name)
	assert.Equal(t, "AVAILABLE", columns[5].Name)
	assert.Equal(t, "NODE SELECTOR", columns[6].Name)
	assert.Equal(t, "AGE", columns[7].Name)
	assert.Equal(t, "CONTAINERS", columns[8].Name)
	assert.Equal(t, "IMAGES", columns[9].Name)
	assert.Equal(t, "SELECTOR", columns[10].Name)

	// Wide columns have priority > 0
	assert.Equal(t, int32(1), columns[8].Priority)
	assert.Equal(t, int32(1), columns[9].Priority)
	assert.Equal(t, int32(1), columns[10].Priority)
}

func TestDaemonSetExtractor_Extract(t *testing.T) {
	e := NewDaemonSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "fluentd",
			"namespace":         "kube-system",
			"creationTimestamp": time.Now().Add(-48 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"selector": map[string]any{
				"matchLabels": map[string]any{
					"app": "fluentd",
				},
			},
			"template": map[string]any{
				"spec": map[string]any{
					"nodeSelector": map[string]any{
						"kubernetes.io/os": "linux",
					},
					"containers": []any{
						map[string]any{
							"name":  "fluentd",
							"image": "fluentd:v1.16",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"desiredNumberScheduled": float64(5),
			"currentNumberScheduled": float64(5),
			"numberReady":            float64(5),
			"updatedNumberScheduled": float64(5),
			"numberAvailable":        float64(5),
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 11)

	assert.Equal(t, "fluentd", result.Cells[0])                // NAME
	assert.Equal(t, "5", result.Cells[1])                      // DESIRED
	assert.Equal(t, "5", result.Cells[2])                      // CURRENT
	assert.Equal(t, "5", result.Cells[3])                      // READY
	assert.Equal(t, "5", result.Cells[4])                      // UP-TO-DATE
	assert.Equal(t, "5", result.Cells[5])                      // AVAILABLE
	assert.Equal(t, "kubernetes.io/os=linux", result.Cells[6]) // NODE SELECTOR
	assert.NotEmpty(t, result.Cells[7])                        // AGE
	assert.Equal(t, "fluentd", result.Cells[8])                // CONTAINERS
	assert.Equal(t, "fluentd:v1.16", result.Cells[9])          // IMAGES
	assert.Equal(t, "app=fluentd", result.Cells[10])           // SELECTOR
}

func TestDaemonSetExtractor_Extract_NoNodeSelector(t *testing.T) {
	e := NewDaemonSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "kube-proxy",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"selector": map[string]any{
				"matchLabels": map[string]any{
					"k8s-app": "kube-proxy",
				},
			},
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "kube-proxy",
							"image": "registry.k8s.io/kube-proxy:v1.28.0",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"desiredNumberScheduled": float64(3),
			"currentNumberScheduled": float64(3),
			"numberReady":            float64(3),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[6]) // No node selector
}

func TestDaemonSetExtractor_Extract_MultipleNodeSelectors(t *testing.T) {
	e := NewDaemonSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "nvidia-driver",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"nodeSelector": map[string]any{
						"accelerator":      "nvidia",
						"kubernetes.io/os": "linux",
					},
					"containers": []any{
						map[string]any{
							"name":  "driver",
							"image": "nvidia/driver:525",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"desiredNumberScheduled": float64(2),
		},
	}

	result := e.Extract(obj)

	// Node selectors should be sorted
	assert.Equal(t, "accelerator=nvidia,kubernetes.io/os=linux", result.Cells[6])
}

func TestDaemonSetExtractor_Extract_RollingUpdate(t *testing.T) {
	e := NewDaemonSetExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "calico-node",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "calico-node",
							"image": "calico/node:v3.26.0",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"desiredNumberScheduled": float64(10),
			"currentNumberScheduled": float64(10),
			"numberReady":            float64(8),
			"updatedNumberScheduled": float64(5),
			"numberAvailable":        float64(8),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "10", result.Cells[1]) // DESIRED
	assert.Equal(t, "10", result.Cells[2]) // CURRENT
	assert.Equal(t, "8", result.Cells[3])  // READY
	assert.Equal(t, "5", result.Cells[4])  // UP-TO-DATE (rolling update)
	assert.Equal(t, "8", result.Cells[5])  // AVAILABLE
}

// ControllerRevision Tests

func TestNewControllerRevisionExtractor(t *testing.T) {
	e := NewControllerRevisionExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "CONTROLLER", columns[1].Name)
	assert.Equal(t, "REVISION", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestControllerRevisionExtractor_Extract_StatefulSet(t *testing.T) {
	e := NewControllerRevisionExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "mysql-7b9f5d8fd",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-1 * time.Hour).Format(time.RFC3339),
			"ownerReferences": []any{
				map[string]any{
					"apiVersion": "apps/v1",
					"kind":       "StatefulSet",
					"name":       "mysql",
					"controller": true,
				},
			},
		},
		"revision": float64(3),
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "mysql-7b9f5d8fd", result.Cells[0])   // NAME
	assert.Equal(t, "StatefulSet/mysql", result.Cells[1]) // CONTROLLER
	assert.Equal(t, "3", result.Cells[2])                 // REVISION
	assert.NotEmpty(t, result.Cells[3])                   // AGE
}

func TestControllerRevisionExtractor_Extract_DaemonSet(t *testing.T) {
	e := NewControllerRevisionExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "fluentd-abc123",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"ownerReferences": []any{
				map[string]any{
					"apiVersion": "apps/v1",
					"kind":       "DaemonSet",
					"name":       "fluentd",
					"controller": true,
				},
			},
		},
		"revision": float64(1),
	}

	result := e.Extract(obj)

	assert.Equal(t, "DaemonSet/fluentd", result.Cells[1])
	assert.Equal(t, "1", result.Cells[2])
}

func TestControllerRevisionExtractor_Extract_NoOwner(t *testing.T) {
	e := NewControllerRevisionExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "orphaned-rev",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"revision": float64(5),
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[1]) // No controller
	assert.Equal(t, "5", result.Cells[2])
}

func TestControllerRevisionExtractor_Extract_NonControllerOwner(t *testing.T) {
	e := NewControllerRevisionExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "shared-rev",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"ownerReferences": []any{
				map[string]any{
					"apiVersion": "apps/v1",
					"kind":       "StatefulSet",
					"name":       "primary",
					"controller": false, // Not the controller
				},
				map[string]any{
					"apiVersion": "apps/v1",
					"kind":       "DaemonSet",
					"name":       "secondary",
					"controller": true, // This is the controller
				},
			},
		},
		"revision": float64(2),
	}

	result := e.Extract(obj)

	// Should pick the controller owner, not the first one
	assert.Equal(t, "DaemonSet/secondary", result.Cells[1])
}

func TestControllerRevisionExtractor_Extract_FallbackToFirstOwner(t *testing.T) {
	e := NewControllerRevisionExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "fallback-rev",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"ownerReferences": []any{
				map[string]any{
					"apiVersion": "apps/v1",
					"kind":       "StatefulSet",
					"name":       "backup",
					// No controller field - should fallback to first
				},
			},
		},
		"revision": float64(1),
	}

	result := e.Extract(obj)

	assert.Equal(t, "StatefulSet/backup", result.Cells[1])
}

package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewServiceExtractor(t *testing.T) {
	e := NewServiceExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 7)

	// Verify default columns (priority 0)
	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, int32(0), columns[0].Priority)
	assert.Equal(t, "TYPE", columns[1].Name)
	assert.Equal(t, "CLUSTER-IP", columns[2].Name)
	assert.Equal(t, "EXTERNAL-IP", columns[3].Name)
	assert.Equal(t, "PORT(S)", columns[4].Name)
	assert.Equal(t, "AGE", columns[5].Name)

	// Verify wide column
	assert.Equal(t, "SELECTOR", columns[6].Name)
	assert.Equal(t, int32(1), columns[6].Priority)
}

func TestServiceExtractor_Extract_ClusterIP(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-service",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-1 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "ClusterIP",
			"clusterIP": "10.96.0.10",
			"ports": []any{
				map[string]any{
					"port":       float64(80),
					"targetPort": float64(8080),
					"protocol":   "TCP",
				},
			},
			"selector": map[string]any{
				"app": "nginx",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 7)

	assert.Equal(t, "my-service", result.Cells[0]) // NAME
	assert.Equal(t, "ClusterIP", result.Cells[1])  // TYPE
	assert.Equal(t, "10.96.0.10", result.Cells[2]) // CLUSTER-IP
	assert.Equal(t, "<none>", result.Cells[3])     // EXTERNAL-IP
	assert.Equal(t, "80/TCP", result.Cells[4])     // PORT(S)
	assert.NotEmpty(t, result.Cells[5])            // AGE
	assert.Equal(t, "app=nginx", result.Cells[6])  // SELECTOR
}

func TestServiceExtractor_Extract_NodePort(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "nodeport-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "NodePort",
			"clusterIP": "10.96.1.20",
			"ports": []any{
				map[string]any{
					"port":     float64(80),
					"nodePort": float64(30080),
					"protocol": "TCP",
				},
				map[string]any{
					"port":     float64(443),
					"nodePort": float64(30443),
					"protocol": "TCP",
				},
			},
			"selector": map[string]any{
				"app":  "web",
				"tier": "frontend",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "nodeport-svc", result.Cells[0])
	assert.Equal(t, "NodePort", result.Cells[1])
	assert.Equal(t, "10.96.1.20", result.Cells[2])
	assert.Equal(t, "<none>", result.Cells[3])
	assert.Equal(t, "80:30080/TCP,443:30443/TCP", result.Cells[4])
	assert.Equal(t, "app=web,tier=frontend", result.Cells[6]) // Sorted
}

func TestServiceExtractor_Extract_LoadBalancer_Pending(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "lb-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "LoadBalancer",
			"clusterIP": "10.96.2.30",
			"ports": []any{
				map[string]any{
					"port":     float64(80),
					"nodePort": float64(31080),
					"protocol": "TCP",
				},
			},
		},
		"status": map[string]any{
			"loadBalancer": map[string]any{},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "lb-svc", result.Cells[0])
	assert.Equal(t, "LoadBalancer", result.Cells[1])
	assert.Equal(t, "<pending>", result.Cells[3]) // No ingress yet
	assert.Equal(t, "80:31080/TCP", result.Cells[4])
}

func TestServiceExtractor_Extract_LoadBalancer_WithIP(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "lb-svc-ready",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "LoadBalancer",
			"clusterIP": "10.96.3.40",
			"ports": []any{
				map[string]any{
					"port":     float64(443),
					"nodePort": float64(32443),
					"protocol": "TCP",
				},
			},
		},
		"status": map[string]any{
			"loadBalancer": map[string]any{
				"ingress": []any{
					map[string]any{
						"ip": "203.0.113.50",
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "lb-svc-ready", result.Cells[0])
	assert.Equal(t, "LoadBalancer", result.Cells[1])
	assert.Equal(t, "203.0.113.50", result.Cells[3])
	assert.Equal(t, "443:32443/TCP", result.Cells[4])
}

func TestServiceExtractor_Extract_LoadBalancer_WithHostname(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "aws-lb-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "LoadBalancer",
			"clusterIP": "10.96.4.50",
			"ports": []any{
				map[string]any{
					"port":     float64(80),
					"nodePort": float64(33080),
					"protocol": "TCP",
				},
			},
		},
		"status": map[string]any{
			"loadBalancer": map[string]any{
				"ingress": []any{
					map[string]any{
						"hostname": "a1234567890.us-west-2.elb.amazonaws.com",
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "a1234567890.us-west-2.elb.amazonaws.com", result.Cells[3])
}

func TestServiceExtractor_Extract_ExternalName(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "external-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":         "ExternalName",
			"externalName": "my.database.example.com",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "external-svc", result.Cells[0])
	assert.Equal(t, "ExternalName", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[2])                  // No ClusterIP for ExternalName
	assert.Equal(t, "my.database.example.com", result.Cells[3]) // EXTERNAL-IP = externalName
	assert.Equal(t, "<none>", result.Cells[4])                  // No ports for ExternalName
}

func TestServiceExtractor_Extract_ExternalIPs(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "external-ip-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "ClusterIP",
			"clusterIP": "10.96.5.60",
			"ports": []any{
				map[string]any{
					"port":     float64(80),
					"protocol": "TCP",
				},
			},
			"externalIPs": []any{
				"192.168.1.100",
				"192.168.1.101",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "192.168.1.100,192.168.1.101", result.Cells[3])
}

func TestServiceExtractor_Extract_MultiplePorts(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "multi-port-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "ClusterIP",
			"clusterIP": "10.96.6.70",
			"ports": []any{
				map[string]any{
					"port":     float64(80),
					"protocol": "TCP",
				},
				map[string]any{
					"port":     float64(443),
					"protocol": "TCP",
				},
				map[string]any{
					"port":     float64(53),
					"protocol": "UDP",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "80/TCP,443/TCP,53/UDP", result.Cells[4])
}

func TestServiceExtractor_Extract_DefaultType(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "default-type-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"clusterIP": "10.96.7.80",
			"ports": []any{
				map[string]any{
					"port": float64(80),
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "ClusterIP", result.Cells[1]) // Default type
	assert.Equal(t, "80/TCP", result.Cells[4])    // Default protocol
}

func TestServiceExtractor_Extract_HeadlessService(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "headless-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "ClusterIP",
			"clusterIP": "None",
			"ports": []any{
				map[string]any{
					"port":     float64(80),
					"protocol": "TCP",
				},
			},
			"selector": map[string]any{
				"app": "statefulset-app",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "headless-svc", result.Cells[0])
	assert.Equal(t, "ClusterIP", result.Cells[1])
	assert.Equal(t, "None", result.Cells[2]) // Headless shows "None"
}

func TestServiceExtractor_Extract_EmptyObject(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 7)

	assert.Equal(t, "<unknown>", result.Cells[0])
	assert.Equal(t, "ClusterIP", result.Cells[1]) // Default
	assert.Equal(t, "<none>", result.Cells[2])
	assert.Equal(t, "<none>", result.Cells[3])
	assert.Equal(t, "<none>", result.Cells[4])
}

func TestServiceExtractor_Extract_NoSelector(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "no-selector-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "ClusterIP",
			"clusterIP": "10.96.8.90",
			"ports": []any{
				map[string]any{
					"port":     float64(80),
					"protocol": "TCP",
				},
			},
			// No selector - this is for services with endpoints defined manually
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[6]) // SELECTOR
}

func TestServiceExtractor_Extract_StructuredData(t *testing.T) {
	e := NewServiceExtractor()
	now := time.Now()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "test-svc",
			"creationTimestamp": now.Format(time.RFC3339),
			"labels": map[string]any{
				"app":     "nginx",
				"version": "v1",
			},
		},
		"spec": map[string]any{
			"type":      "LoadBalancer",
			"clusterIP": "10.96.0.10",
			"ports": []any{
				map[string]any{
					"port":     float64(80),
					"protocol": "TCP",
				},
			},
			"selector": map[string]any{
				"app": "nginx",
			},
			"externalIPs": []any{
				"192.168.1.100",
			},
		},
		"status": map[string]any{
			"loadBalancer": map[string]any{
				"ingress": []any{
					map[string]any{
						"ip": "203.0.113.50",
					},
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
	assert.Equal(t, "v1", labels["version"])

	// Verify externalIPs (includes both spec.externalIPs and status.loadBalancer.ingress)
	// Note: externalIPs is []any for structpb compatibility
	externalIPs, ok := result.StructuredData["externalIPs"].([]any)
	require.True(t, ok, "structured_data should have externalIPs as []any")
	assert.Contains(t, externalIPs, "192.168.1.100")
	assert.Contains(t, externalIPs, "203.0.113.50")

	// Verify selector (now map[string]any for structpb compatibility)
	selector, ok := result.StructuredData["selector"].(map[string]any)
	require.True(t, ok, "structured_data should have selector")
	assert.Equal(t, "nginx", selector["app"])

	// Verify CreationTimestamp
	assert.False(t, result.CreationTimestamp.IsZero())

	// Verify creationTimestamp in structured_data
	_, hasCreationTS := result.StructuredData["creationTimestamp"]
	assert.True(t, hasCreationTS, "structured_data should have creationTimestamp")
}

func TestServiceExtractor_Extract_StructuredData_Minimal(t *testing.T) {
	e := NewServiceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "minimal-svc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type":      "ClusterIP",
			"clusterIP": "10.96.0.20",
		},
	}

	result := e.Extract(obj)

	// StructuredData should have creationTimestamp even without labels/externalIPs/selector
	require.NotNil(t, result.StructuredData)
	_, hasCreationTS := result.StructuredData["creationTimestamp"]
	assert.True(t, hasCreationTS, "structured_data should have creationTimestamp")

	// No labels, externalIPs, or selector
	_, hasLabels := result.StructuredData["labels"]
	assert.False(t, hasLabels)

	// CreationTimestamp field should still be set
	assert.False(t, result.CreationTimestamp.IsZero())
}

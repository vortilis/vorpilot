// networking_test.go contains tests for networking/ extractors:
// Ingress, IngressClass, NetworkPolicy, ServiceCIDR, IPAddress
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ingress Tests

func TestNewIngressExtractor(t *testing.T) {
	e := NewIngressExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 6)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "CLASS", columns[1].Name)
	assert.Equal(t, "HOSTS", columns[2].Name)
	assert.Equal(t, "ADDRESS", columns[3].Name)
	assert.Equal(t, "PORTS", columns[4].Name)
	assert.Equal(t, "AGE", columns[5].Name)
}

func TestIngressExtractor_Extract(t *testing.T) {
	e := NewIngressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-ingress",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-24 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"ingressClassName": "nginx",
			"rules": []any{
				map[string]any{
					"host": "example.com",
					"http": map[string]any{
						"paths": []any{
							map[string]any{
								"path":     "/",
								"pathType": "Prefix",
							},
						},
					},
				},
			},
		},
		"status": map[string]any{
			"loadBalancer": map[string]any{
				"ingress": []any{
					map[string]any{
						"ip": "192.168.1.100",
					},
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 6)

	assert.Equal(t, "my-ingress", result.Cells[0])    // NAME
	assert.Equal(t, "nginx", result.Cells[1])         // CLASS
	assert.Equal(t, "example.com", result.Cells[2])   // HOSTS
	assert.Equal(t, "192.168.1.100", result.Cells[3]) // ADDRESS
	assert.Equal(t, "80", result.Cells[4])            // PORTS
	assert.NotEmpty(t, result.Cells[5])               // AGE
}

func TestIngressExtractor_Extract_WithTLS(t *testing.T) {
	e := NewIngressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "secure-ingress",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"ingressClassName": "nginx",
			"tls": []any{
				map[string]any{
					"hosts":      []any{"secure.example.com"},
					"secretName": "tls-secret",
				},
			},
			"rules": []any{
				map[string]any{
					"host": "secure.example.com",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "80, 443", result.Cells[4]) // PORTS with TLS
}

func TestIngressExtractor_Extract_MultipleHosts(t *testing.T) {
	e := NewIngressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "multi-host",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"rules": []any{
				map[string]any{"host": "api.example.com"},
				map[string]any{"host": "www.example.com"},
				map[string]any{"host": "admin.example.com"},
			},
		},
	}

	result := e.Extract(obj)

	// Hosts should be sorted
	assert.Equal(t, "admin.example.com,api.example.com,www.example.com", result.Cells[2])
}

func TestIngressExtractor_Extract_NoHosts(t *testing.T) {
	e := NewIngressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "wildcard-ingress",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"rules": []any{
				map[string]any{
					// No host - catch all
					"http": map[string]any{},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "*", result.Cells[2]) // HOSTS
}

func TestIngressExtractor_Extract_LegacyAnnotation(t *testing.T) {
	e := NewIngressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "legacy-ingress",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"annotations": map[string]any{
				"kubernetes.io/ingress.class": "traefik",
			},
		},
		"spec": map[string]any{
			// No ingressClassName
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "traefik", result.Cells[1]) // CLASS from annotation
}

func TestIngressExtractor_Extract_HostnameAddress(t *testing.T) {
	e := NewIngressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "aws-ingress",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"ingressClassName": "alb",
		},
		"status": map[string]any{
			"loadBalancer": map[string]any{
				"ingress": []any{
					map[string]any{
						"hostname": "abc123.us-east-1.elb.amazonaws.com",
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "abc123.us-east-1.elb.amazonaws.com", result.Cells[3])
}

// IngressClass Tests

func TestNewIngressClassExtractor(t *testing.T) {
	e := NewIngressClassExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "CONTROLLER", columns[1].Name)
	assert.Equal(t, "PARAMETERS", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestIngressClassExtractor_Extract(t *testing.T) {
	e := NewIngressClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "nginx",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"controller": "k8s.io/ingress-nginx",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "nginx", result.Cells[0])                // NAME
	assert.Equal(t, "k8s.io/ingress-nginx", result.Cells[1]) // CONTROLLER
	assert.Equal(t, "<none>", result.Cells[2])               // PARAMETERS
}

func TestIngressClassExtractor_Extract_WithParameters(t *testing.T) {
	e := NewIngressClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "custom-nginx",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"controller": "k8s.io/ingress-nginx",
			"parameters": map[string]any{
				"apiGroup": "networking.example.com",
				"kind":     "IngressParameters",
				"name":     "custom-config",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "IngressParameters.networking.example.com/custom-config", result.Cells[2])
}

func TestIngressClassExtractor_Extract_ParametersNoGroup(t *testing.T) {
	e := NewIngressClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "simple-class",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"controller": "example.com/controller",
			"parameters": map[string]any{
				"kind": "ConfigMap",
				"name": "ingress-config",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "ConfigMap/ingress-config", result.Cells[2])
}

// NetworkPolicy Tests

func TestNewNetworkPolicyExtractor(t *testing.T) {
	e := NewNetworkPolicyExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "POD-SELECTOR", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestNetworkPolicyExtractor_Extract(t *testing.T) {
	e := NewNetworkPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "allow-web",
			"namespace":         "default",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"podSelector": map[string]any{
				"matchLabels": map[string]any{
					"app":  "web",
					"tier": "frontend",
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "allow-web", result.Cells[0])
	assert.Equal(t, "app=web,tier=frontend", result.Cells[1])
}

func TestNetworkPolicyExtractor_Extract_AllPods(t *testing.T) {
	e := NewNetworkPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "default-deny",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"podSelector": map[string]any{}, // Empty selector = all pods
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<all>", result.Cells[1])
}

func TestNetworkPolicyExtractor_Extract_MatchExpressions(t *testing.T) {
	e := NewNetworkPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "complex-policy",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"podSelector": map[string]any{
				"matchExpressions": []any{
					map[string]any{
						"key":      "app",
						"operator": "In",
						"values":   []any{"web", "api"},
					},
					map[string]any{
						"key":      "tier",
						"operator": "NotIn",
						"values":   []any{"database"},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Contains(t, result.Cells[1], "app in (web,api)")
	assert.Contains(t, result.Cells[1], "tier notin (database)")
}

func TestNetworkPolicyExtractor_Extract_ExistsOperator(t *testing.T) {
	e := NewNetworkPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "exists-policy",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"podSelector": map[string]any{
				"matchExpressions": []any{
					map[string]any{
						"key":      "monitoring",
						"operator": "Exists",
					},
					map[string]any{
						"key":      "deprecated",
						"operator": "DoesNotExist",
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Contains(t, result.Cells[1], "monitoring")
	assert.Contains(t, result.Cells[1], "!deprecated")
}

// ServiceCIDR Tests

func TestNewServiceCIDRExtractor(t *testing.T) {
	e := NewServiceCIDRExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "CIDRS", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestServiceCIDRExtractor_Extract(t *testing.T) {
	e := NewServiceCIDRExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "kubernetes",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"cidrs": []any{"10.96.0.0/12"},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "kubernetes", result.Cells[0])
	assert.Equal(t, "10.96.0.0/12", result.Cells[1])
}

func TestServiceCIDRExtractor_Extract_MultipleCIDRs(t *testing.T) {
	e := NewServiceCIDRExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "dual-stack",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"cidrs": []any{
				"10.96.0.0/12",
				"fd00:10:96::/108",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "10.96.0.0/12,fd00:10:96::/108", result.Cells[1])
}

func TestServiceCIDRExtractor_Extract_NoCIDRs(t *testing.T) {
	e := NewServiceCIDRExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[1])
}

// IPAddress Tests

func TestNewIPAddressExtractor(t *testing.T) {
	e := NewIPAddressExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "PARENT REF", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestIPAddressExtractor_Extract(t *testing.T) {
	e := NewIPAddressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "10.96.0.1",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"parentRef": map[string]any{
				"group":     "",
				"resource":  "services",
				"namespace": "default",
				"name":      "kubernetes",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "10.96.0.1", result.Cells[0])
	assert.Equal(t, "services/default/kubernetes", result.Cells[1])
}

func TestIPAddressExtractor_Extract_WithGroup(t *testing.T) {
	e := NewIPAddressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "192.168.1.50",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"parentRef": map[string]any{
				"group":     "gateway.networking.k8s.io",
				"resource":  "gateways",
				"namespace": "ingress",
				"name":      "main-gateway",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "gateways.gateway.networking.k8s.io/ingress/main-gateway", result.Cells[1])
}

func TestIPAddressExtractor_Extract_ClusterScoped(t *testing.T) {
	e := NewIPAddressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "10.0.0.1",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"parentRef": map[string]any{
				"resource": "nodes",
				"name":     "worker-1",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "nodes/worker-1", result.Cells[1]) // No namespace for cluster-scoped
}

func TestIPAddressExtractor_Extract_NoParentRef(t *testing.T) {
	e := NewIPAddressExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "orphan-ip",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[1])
}

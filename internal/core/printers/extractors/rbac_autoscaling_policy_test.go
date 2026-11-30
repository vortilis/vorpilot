// rbac_autoscaling_policy_test.go contains tests for rbac, autoscaling and policy extractors:
// RoleBinding, ClusterRoleBinding, HPA, PodDisruptionBudget
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RoleBinding Tests

func TestNewRoleBindingExtractor(t *testing.T) {
	e := NewRoleBindingExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 6)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "ROLE", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
	assert.Equal(t, "USERS", columns[3].Name)
	assert.Equal(t, "GROUPS", columns[4].Name)
	assert.Equal(t, "SERVICEACCOUNTS", columns[5].Name)

	// Wide columns
	assert.Equal(t, int32(1), columns[3].Priority)
	assert.Equal(t, int32(1), columns[4].Priority)
	assert.Equal(t, int32(1), columns[5].Priority)
}

func TestRoleBindingExtractor_Extract(t *testing.T) {
	e := NewRoleBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "read-pods",
			"namespace":         "default",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"roleRef": map[string]any{
			"apiGroup": "rbac.authorization.k8s.io",
			"kind":     "Role",
			"name":     "pod-reader",
		},
		"subjects": []any{
			map[string]any{
				"kind": "User",
				"name": "alice",
			},
			map[string]any{
				"kind":      "ServiceAccount",
				"name":      "default",
				"namespace": "kube-system",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 6)

	assert.Equal(t, "read-pods", result.Cells[0])           // NAME
	assert.Equal(t, "Role/pod-reader", result.Cells[1])     // ROLE
	assert.NotEmpty(t, result.Cells[2])                     // AGE
	assert.Equal(t, "alice", result.Cells[3])               // USERS
	assert.Equal(t, "<none>", result.Cells[4])              // GROUPS
	assert.Equal(t, "kube-system/default", result.Cells[5]) // SERVICEACCOUNTS
}

func TestRoleBindingExtractor_Extract_ClusterRole(t *testing.T) {
	e := NewRoleBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "cluster-admin-binding",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"roleRef": map[string]any{
			"kind": "ClusterRole",
			"name": "cluster-admin",
		},
		"subjects": []any{
			map[string]any{
				"kind": "Group",
				"name": "system:masters",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "ClusterRole/cluster-admin", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[3])         // USERS
	assert.Equal(t, "system:masters", result.Cells[4]) // GROUPS
	assert.Equal(t, "<none>", result.Cells[5])         // SERVICEACCOUNTS
}

func TestRoleBindingExtractor_Extract_MultipleSubjects(t *testing.T) {
	e := NewRoleBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "multi-subject",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"roleRef": map[string]any{
			"kind": "Role",
			"name": "viewer",
		},
		"subjects": []any{
			map[string]any{"kind": "User", "name": "alice"},
			map[string]any{"kind": "User", "name": "bob"},
			map[string]any{"kind": "Group", "name": "developers"},
			map[string]any{"kind": "Group", "name": "qa-team"},
			map[string]any{"kind": "ServiceAccount", "name": "ci", "namespace": "ci-cd"},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "alice, bob", result.Cells[3])
	assert.Equal(t, "developers, qa-team", result.Cells[4])
	assert.Equal(t, "ci-cd/ci", result.Cells[5])
}

// ClusterRoleBinding Tests

func TestNewClusterRoleBindingExtractor(t *testing.T) {
	e := NewClusterRoleBindingExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 6)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "CLUSTERROLE", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestClusterRoleBindingExtractor_Extract(t *testing.T) {
	e := NewClusterRoleBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "system:kube-proxy",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"roleRef": map[string]any{
			"apiGroup": "rbac.authorization.k8s.io",
			"kind":     "ClusterRole",
			"name":     "system:node-proxier",
		},
		"subjects": []any{
			map[string]any{
				"kind":      "ServiceAccount",
				"name":      "kube-proxy",
				"namespace": "kube-system",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 6)

	assert.Equal(t, "system:kube-proxy", result.Cells[0])
	assert.Equal(t, "system:node-proxier", result.Cells[1]) // Just the name, not Kind/
	assert.Equal(t, "<none>", result.Cells[3])              // USERS
	assert.Equal(t, "<none>", result.Cells[4])              // GROUPS
	assert.Equal(t, "kube-system/kube-proxy", result.Cells[5])
}

func TestClusterRoleBindingExtractor_Extract_AdminBinding(t *testing.T) {
	e := NewClusterRoleBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "platform-admins",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"roleRef": map[string]any{
			"kind": "ClusterRole",
			"name": "cluster-admin",
		},
		"subjects": []any{
			map[string]any{"kind": "User", "name": "admin@example.com"},
			map[string]any{"kind": "Group", "name": "platform-admins"},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "cluster-admin", result.Cells[1])
	assert.Equal(t, "admin@example.com", result.Cells[3])
	assert.Equal(t, "platform-admins", result.Cells[4])
}

// HPA Tests

func TestNewHPAExtractor(t *testing.T) {
	e := NewHPAExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 7)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "REFERENCE", columns[1].Name)
	assert.Equal(t, "TARGETS", columns[2].Name)
	assert.Equal(t, "MINPODS", columns[3].Name)
	assert.Equal(t, "MAXPODS", columns[4].Name)
	assert.Equal(t, "REPLICAS", columns[5].Name)
	assert.Equal(t, "AGE", columns[6].Name)
}

func TestHPAExtractor_Extract_V2CPU(t *testing.T) {
	e := NewHPAExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "php-apache",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"name":       "php-apache",
			},
			"minReplicas": float64(1),
			"maxReplicas": float64(10),
			"metrics": []any{
				map[string]any{
					"type": "Resource",
					"resource": map[string]any{
						"name": "cpu",
						"target": map[string]any{
							"type":               "Utilization",
							"averageUtilization": float64(50),
						},
					},
				},
			},
		},
		"status": map[string]any{
			"currentReplicas": float64(3),
			"currentMetrics": []any{
				map[string]any{
					"type": "Resource",
					"resource": map[string]any{
						"name": "cpu",
						"current": map[string]any{
							"averageUtilization": float64(75),
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 7)

	assert.Equal(t, "php-apache", result.Cells[0])
	assert.Equal(t, "Deployment/php-apache", result.Cells[1])
	assert.Equal(t, "cpu 75%/50%", result.Cells[2]) // TARGETS
	assert.Equal(t, "1", result.Cells[3])           // MINPODS
	assert.Equal(t, "10", result.Cells[4])          // MAXPODS
	assert.Equal(t, "3", result.Cells[5])           // REPLICAS
}

func TestHPAExtractor_Extract_V1(t *testing.T) {
	e := NewHPAExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "legacy-hpa",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{
				"kind": "Deployment",
				"name": "my-app",
			},
			"maxReplicas":                    float64(5),
			"targetCPUUtilizationPercentage": float64(80),
		},
		"status": map[string]any{
			"currentReplicas":                 float64(2),
			"currentCPUUtilizationPercentage": float64(60),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Deployment/my-app", result.Cells[1])
	assert.Equal(t, "cpu 60%/80%", result.Cells[2])
	assert.Equal(t, "1", result.Cells[3]) // Default minReplicas
	assert.Equal(t, "5", result.Cells[4])
	assert.Equal(t, "2", result.Cells[5])
}

func TestHPAExtractor_Extract_NoStatus(t *testing.T) {
	e := NewHPAExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "new-hpa",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{
				"kind": "Deployment",
				"name": "new-app",
			},
			"minReplicas": float64(2),
			"maxReplicas": float64(8),
			"metrics": []any{
				map[string]any{
					"type": "Resource",
					"resource": map[string]any{
						"name": "cpu",
						"target": map[string]any{
							"type":               "Utilization",
							"averageUtilization": float64(60),
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Contains(t, result.Cells[2], "<unknown>/60%")
	assert.Equal(t, "2", result.Cells[3])
	assert.Equal(t, "8", result.Cells[4])
	assert.Equal(t, "0", result.Cells[5]) // No current replicas
}

func TestHPAExtractor_Extract_MultipleMetrics(t *testing.T) {
	e := NewHPAExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "multi-metric-hpa",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{
				"kind": "Deployment",
				"name": "api",
			},
			"maxReplicas": float64(20),
			"metrics": []any{
				map[string]any{
					"type": "Resource",
					"resource": map[string]any{
						"name": "cpu",
						"target": map[string]any{
							"type":               "Utilization",
							"averageUtilization": float64(50),
						},
					},
				},
				map[string]any{
					"type": "Resource",
					"resource": map[string]any{
						"name": "memory",
						"target": map[string]any{
							"type":               "Utilization",
							"averageUtilization": float64(70),
						},
					},
				},
			},
		},
		"status": map[string]any{
			"currentReplicas": float64(5),
		},
	}

	result := e.Extract(obj)

	// Should show both metrics
	assert.Contains(t, result.Cells[2], "cpu")
	assert.Contains(t, result.Cells[2], "memory")
}

// PodDisruptionBudget Tests

func TestNewPDBExtractor(t *testing.T) {
	e := NewPDBExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 5)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "MIN AVAILABLE", columns[1].Name)
	assert.Equal(t, "MAX UNAVAILABLE", columns[2].Name)
	assert.Equal(t, "ALLOWED DISRUPTIONS", columns[3].Name)
	assert.Equal(t, "AGE", columns[4].Name)
}

func TestPDBExtractor_Extract_MinAvailable(t *testing.T) {
	e := NewPDBExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "zk-pdb",
			"namespace":         "default",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"minAvailable": float64(2),
			"selector": map[string]any{
				"matchLabels": map[string]any{
					"app": "zookeeper",
				},
			},
		},
		"status": map[string]any{
			"currentHealthy":     float64(3),
			"desiredHealthy":     float64(2),
			"disruptionsAllowed": float64(1),
			"expectedPods":       float64(3),
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 5)

	assert.Equal(t, "zk-pdb", result.Cells[0])
	assert.Equal(t, "2", result.Cells[1])   // MIN AVAILABLE
	assert.Equal(t, "N/A", result.Cells[2]) // MAX UNAVAILABLE (not set)
	assert.Equal(t, "1", result.Cells[3])   // ALLOWED DISRUPTIONS
}

func TestPDBExtractor_Extract_MaxUnavailable(t *testing.T) {
	e := NewPDBExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "web-pdb",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"maxUnavailable": float64(1),
		},
		"status": map[string]any{
			"disruptionsAllowed": float64(1),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "N/A", result.Cells[1]) // MIN AVAILABLE (not set)
	assert.Equal(t, "1", result.Cells[2])   // MAX UNAVAILABLE
	assert.Equal(t, "1", result.Cells[3])
}

func TestPDBExtractor_Extract_Percentage(t *testing.T) {
	e := NewPDBExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "percentage-pdb",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"minAvailable": "50%", // Percentage as string
		},
		"status": map[string]any{
			"disruptionsAllowed": float64(2),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "50%", result.Cells[1])
	assert.Equal(t, "N/A", result.Cells[2])
	assert.Equal(t, "2", result.Cells[3])
}

func TestPDBExtractor_Extract_MaxUnavailablePercentage(t *testing.T) {
	e := NewPDBExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "max-percent-pdb",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"maxUnavailable": "25%",
		},
		"status": map[string]any{
			"disruptionsAllowed": float64(3),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "N/A", result.Cells[1])
	assert.Equal(t, "25%", result.Cells[2])
	assert.Equal(t, "3", result.Cells[3])
}

func TestPDBExtractor_Extract_NoDisruptionsAllowed(t *testing.T) {
	e := NewPDBExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "strict-pdb",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"minAvailable": float64(3),
		},
		"status": map[string]any{
			"currentHealthy":     float64(3),
			"desiredHealthy":     float64(3),
			"disruptionsAllowed": float64(0),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "3", result.Cells[1])
	assert.Equal(t, "0", result.Cells[3]) // No disruptions allowed
}

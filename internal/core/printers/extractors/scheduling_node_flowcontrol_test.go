// scheduling_node_flowcontrol_test.go contains tests for scheduling, node and flowcontrol extractors:
// PriorityClass, Workload, RuntimeClass, FlowSchema, PriorityLevelConfiguration
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// PriorityClass Tests

func TestNewPriorityClassExtractor(t *testing.T) {
	e := NewPriorityClassExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 5)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "VALUE", columns[1].Name)
	assert.Equal(t, "GLOBAL-DEFAULT", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
	assert.Equal(t, "PREEMPTIONPOLICY", columns[4].Name)
}

func TestPriorityClassExtractor_Extract(t *testing.T) {
	e := NewPriorityClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "high-priority",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"value":            float64(1000000),
		"globalDefault":    false,
		"preemptionPolicy": "PreemptLowerPriority",
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 5)

	assert.Equal(t, "high-priority", result.Cells[0])
	assert.Equal(t, "1000000", result.Cells[1])
	assert.Equal(t, "false", result.Cells[2])
	assert.NotEmpty(t, result.Cells[3]) // AGE
	assert.Equal(t, "PreemptLowerPriority", result.Cells[4])
}

func TestPriorityClassExtractor_Extract_GlobalDefault(t *testing.T) {
	e := NewPriorityClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "default-priority",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"value":         float64(0),
		"globalDefault": true,
	}

	result := e.Extract(obj)

	assert.Equal(t, "default-priority", result.Cells[0])
	assert.Equal(t, "0", result.Cells[1])
	assert.Equal(t, "true", result.Cells[2])
	assert.Equal(t, "PreemptLowerPriority", result.Cells[4]) // Default
}

func TestPriorityClassExtractor_Extract_Never(t *testing.T) {
	e := NewPriorityClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "critical-no-preempt",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"value":            float64(2000000000),
		"preemptionPolicy": "Never",
	}

	result := e.Extract(obj)

	assert.Equal(t, "2000000000", result.Cells[1])
	assert.Equal(t, "Never", result.Cells[4])
}

// Workload Tests

func TestNewWorkloadExtractor(t *testing.T) {
	e := NewWorkloadExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 2)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "AGE", columns[1].Name)
}

func TestWorkloadExtractor_Extract(t *testing.T) {
	e := NewWorkloadExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-workload",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 2)

	assert.Equal(t, "my-workload", result.Cells[0])
	assert.NotEmpty(t, result.Cells[1]) // AGE
}

// RuntimeClass Tests

func TestNewRuntimeClassExtractor(t *testing.T) {
	e := NewRuntimeClassExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "HANDLER", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestRuntimeClassExtractor_Extract(t *testing.T) {
	e := NewRuntimeClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "gvisor",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"handler": "runsc",
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "gvisor", result.Cells[0])
	assert.Equal(t, "runsc", result.Cells[1])
	assert.NotEmpty(t, result.Cells[2]) // AGE
}

func TestRuntimeClassExtractor_Extract_Kata(t *testing.T) {
	e := NewRuntimeClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "kata-containers",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"handler": "kata-qemu",
	}

	result := e.Extract(obj)

	assert.Equal(t, "kata-containers", result.Cells[0])
	assert.Equal(t, "kata-qemu", result.Cells[1])
}

func TestRuntimeClassExtractor_Extract_NoHandler(t *testing.T) {
	e := NewRuntimeClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "no-handler",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[1])
}

// FlowSchema Tests

func TestNewFlowSchemaExtractor(t *testing.T) {
	e := NewFlowSchemaExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 6)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "PRIORITYLEVEL", columns[1].Name)
	assert.Equal(t, "MATCHINGPRECEDENCE", columns[2].Name)
	assert.Equal(t, "DISTINGUISHERMETHOD", columns[3].Name)
	assert.Equal(t, "AGE", columns[4].Name)
	assert.Equal(t, "MISSINGPL", columns[5].Name)
}

func TestFlowSchemaExtractor_Extract(t *testing.T) {
	e := NewFlowSchemaExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "system-nodes",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"priorityLevelConfiguration": map[string]any{
				"name": "system",
			},
			"matchingPrecedence": float64(900),
			"distinguisherMethod": map[string]any{
				"type": "ByUser",
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Dangling",
					"status": "False",
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 6)

	assert.Equal(t, "system-nodes", result.Cells[0])
	assert.Equal(t, "system", result.Cells[1])
	assert.Equal(t, "900", result.Cells[2])
	assert.Equal(t, "ByUser", result.Cells[3])
	assert.NotEmpty(t, result.Cells[4])  // AGE
	assert.Equal(t, "", result.Cells[5]) // No missing PL
}

func TestFlowSchemaExtractor_Extract_MissingPL(t *testing.T) {
	e := NewFlowSchemaExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "dangling-flow",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"priorityLevelConfiguration": map[string]any{
				"name": "missing-pl",
			},
			"matchingPrecedence": float64(1000),
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Dangling",
					"status": "True",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "missing-pl", result.Cells[1])
	assert.Equal(t, "missing-pl", result.Cells[5]) // Missing PL shown
}

func TestFlowSchemaExtractor_Extract_ByNamespace(t *testing.T) {
	e := NewFlowSchemaExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "namespace-isolated",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"priorityLevelConfiguration": map[string]any{
				"name": "workload-low",
			},
			"matchingPrecedence": float64(1000),
			"distinguisherMethod": map[string]any{
				"type": "ByNamespace",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "ByNamespace", result.Cells[3])
}

// PriorityLevelConfiguration Tests

func TestNewPriorityLevelConfigurationExtractor(t *testing.T) {
	e := NewPriorityLevelConfigurationExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 7)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "TYPE", columns[1].Name)
	assert.Equal(t, "NOMINALCONCURRENCYSHARES", columns[2].Name)
	assert.Equal(t, "QUEUES", columns[3].Name)
	assert.Equal(t, "HANDSIZE", columns[4].Name)
	assert.Equal(t, "QUEUELENGTHLIMIT", columns[5].Name)
	assert.Equal(t, "AGE", columns[6].Name)
}

func TestPriorityLevelConfigurationExtractor_Extract(t *testing.T) {
	e := NewPriorityLevelConfigurationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "workload-high",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type": "Limited",
			"limited": map[string]any{
				"nominalConcurrencyShares": float64(40),
				"limitResponse": map[string]any{
					"type": "Queue",
					"queuing": map[string]any{
						"queues":           float64(128),
						"handSize":         float64(6),
						"queueLengthLimit": float64(50),
					},
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 7)

	assert.Equal(t, "workload-high", result.Cells[0])
	assert.Equal(t, "Limited", result.Cells[1])
	assert.Equal(t, "40", result.Cells[2])
	assert.Equal(t, "128", result.Cells[3])
	assert.Equal(t, "6", result.Cells[4])
	assert.Equal(t, "50", result.Cells[5])
	assert.NotEmpty(t, result.Cells[6]) // AGE
}

func TestPriorityLevelConfigurationExtractor_Extract_Exempt(t *testing.T) {
	e := NewPriorityLevelConfigurationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "exempt",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type": "Exempt",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "exempt", result.Cells[0])
	assert.Equal(t, "Exempt", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[2]) // No concurrency for exempt
	assert.Equal(t, "<none>", result.Cells[3])
	assert.Equal(t, "<none>", result.Cells[4])
	assert.Equal(t, "<none>", result.Cells[5])
}

func TestPriorityLevelConfigurationExtractor_Extract_LegacyShares(t *testing.T) {
	e := NewPriorityLevelConfigurationExtractor()

	// Using deprecated assuredConcurrencyShares
	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "legacy-config",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"type": "Limited",
			"limited": map[string]any{
				"assuredConcurrencyShares": float64(30),
				"limitResponse": map[string]any{
					"type": "Queue",
					"queuing": map[string]any{
						"queues":           float64(64),
						"handSize":         float64(8),
						"queueLengthLimit": float64(100),
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "30", result.Cells[2]) // Fallback to legacy field
	assert.Equal(t, "64", result.Cells[3])
}

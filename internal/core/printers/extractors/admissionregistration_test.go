// admissionregistration_test.go contains tests for admissionregistration/ extractors:
// MutatingWebhookConfiguration, ValidatingWebhookConfiguration, ValidatingAdmissionPolicy,
// ValidatingAdmissionPolicyBinding, MutatingAdmissionPolicy, MutatingAdmissionPolicyBinding
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MutatingWebhookConfiguration Tests

func TestNewMutatingWebhookConfigurationExtractor(t *testing.T) {
	e := NewMutatingWebhookConfigurationExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "WEBHOOKS", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestMutatingWebhookConfigurationExtractor_Extract(t *testing.T) {
	e := NewMutatingWebhookConfigurationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "istio-sidecar-injector",
			"creationTimestamp": time.Now().Add(-24 * time.Hour).Format(time.RFC3339),
		},
		"webhooks": []any{
			map[string]any{
				"name":          "sidecar-injector.istio.io",
				"clientConfig":  map[string]any{},
				"failurePolicy": "Fail",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "istio-sidecar-injector", result.Cells[0])
	assert.Equal(t, "1", result.Cells[1]) // 1 webhook
	assert.NotEmpty(t, result.Cells[2])
}

func TestMutatingWebhookConfigurationExtractor_Extract_MultipleWebhooks(t *testing.T) {
	e := NewMutatingWebhookConfigurationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "cert-manager-webhook",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"webhooks": []any{
			map[string]any{"name": "webhook1"},
			map[string]any{"name": "webhook2"},
			map[string]any{"name": "webhook3"},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "3", result.Cells[1])
}

func TestMutatingWebhookConfigurationExtractor_Extract_NoWebhooks(t *testing.T) {
	e := NewMutatingWebhookConfigurationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty-mutating",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "0", result.Cells[1])
}

// ValidatingWebhookConfiguration Tests

func TestNewValidatingWebhookConfigurationExtractor(t *testing.T) {
	e := NewValidatingWebhookConfigurationExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "WEBHOOKS", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestValidatingWebhookConfigurationExtractor_Extract(t *testing.T) {
	e := NewValidatingWebhookConfigurationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "gatekeeper-validating-webhook",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"webhooks": []any{
			map[string]any{
				"name":          "validation.gatekeeper.sh",
				"clientConfig":  map[string]any{},
				"failurePolicy": "Ignore",
			},
			map[string]any{
				"name":          "check-ignore-label.gatekeeper.sh",
				"clientConfig":  map[string]any{},
				"failurePolicy": "Ignore",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "gatekeeper-validating-webhook", result.Cells[0])
	assert.Equal(t, "2", result.Cells[1])
}

// ValidatingAdmissionPolicy Tests

func TestNewValidatingAdmissionPolicyExtractor(t *testing.T) {
	e := NewValidatingAdmissionPolicyExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "VALIDATIONS", columns[1].Name)
	assert.Equal(t, "PARAMKIND", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestValidatingAdmissionPolicyExtractor_Extract(t *testing.T) {
	e := NewValidatingAdmissionPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "require-labels",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"validations": []any{
				map[string]any{
					"expression": "object.metadata.labels.size() > 0",
					"message":    "All resources must have at least one label",
				},
			},
			"paramKind": map[string]any{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "require-labels", result.Cells[0])
	assert.Equal(t, "1", result.Cells[1]) // 1 validation
	assert.Equal(t, "v1/ConfigMap", result.Cells[2])
}

func TestValidatingAdmissionPolicyExtractor_Extract_MultipleValidations(t *testing.T) {
	e := NewValidatingAdmissionPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "complex-policy",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"validations": []any{
				map[string]any{"expression": "rule1"},
				map[string]any{"expression": "rule2"},
				map[string]any{"expression": "rule3"},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "3", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[2]) // No paramKind
}

func TestValidatingAdmissionPolicyExtractor_Extract_NoValidations(t *testing.T) {
	e := NewValidatingAdmissionPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty-policy",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{},
	}

	result := e.Extract(obj)

	assert.Equal(t, "0", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[2])
}

// ValidatingAdmissionPolicyBinding Tests

func TestNewValidatingAdmissionPolicyBindingExtractor(t *testing.T) {
	e := NewValidatingAdmissionPolicyBindingExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "POLICYNAME", columns[1].Name)
	assert.Equal(t, "PARAMREF", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestValidatingAdmissionPolicyBindingExtractor_Extract(t *testing.T) {
	e := NewValidatingAdmissionPolicyBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "require-labels-binding",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"policyName": "require-labels",
			"paramRef": map[string]any{
				"name":      "label-config",
				"namespace": "default",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "require-labels-binding", result.Cells[0])
	assert.Equal(t, "require-labels", result.Cells[1])
	assert.Equal(t, "default/label-config", result.Cells[2])
}

func TestValidatingAdmissionPolicyBindingExtractor_Extract_NoNamespace(t *testing.T) {
	e := NewValidatingAdmissionPolicyBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "cluster-binding",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"policyName": "cluster-policy",
			"paramRef": map[string]any{
				"name": "cluster-config",
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "cluster-config", result.Cells[2]) // No namespace prefix
}

func TestValidatingAdmissionPolicyBindingExtractor_Extract_SelectorParamRef(t *testing.T) {
	e := NewValidatingAdmissionPolicyBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "selector-binding",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"policyName": "dynamic-policy",
			"paramRef": map[string]any{
				"selector": map[string]any{
					"matchLabels": map[string]any{
						"config-type": "policy-params",
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<selector>", result.Cells[2])
}

func TestValidatingAdmissionPolicyBindingExtractor_Extract_NoParamRef(t *testing.T) {
	e := NewValidatingAdmissionPolicyBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "no-params-binding",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"policyName": "simple-policy",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[2])
}

// MutatingAdmissionPolicy Tests

func TestNewMutatingAdmissionPolicyExtractor(t *testing.T) {
	e := NewMutatingAdmissionPolicyExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "MUTATIONS", columns[1].Name)
	assert.Equal(t, "PARAMKIND", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestMutatingAdmissionPolicyExtractor_Extract(t *testing.T) {
	e := NewMutatingAdmissionPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "add-sidecar",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"mutations": []any{
				map[string]any{
					"patchType": "JSONPatch",
					"jsonPatch": map[string]any{
						"expression": "add sidecar container",
					},
				},
			},
			"paramKind": map[string]any{
				"apiVersion": "example.com/v1",
				"kind":       "SidecarConfig",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "add-sidecar", result.Cells[0])
	assert.Equal(t, "1", result.Cells[1])
	assert.Equal(t, "example.com/v1/SidecarConfig", result.Cells[2])
}

func TestMutatingAdmissionPolicyExtractor_Extract_NoMutations(t *testing.T) {
	e := NewMutatingAdmissionPolicyExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty-mutation",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{},
	}

	result := e.Extract(obj)

	assert.Equal(t, "0", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[2])
}

// MutatingAdmissionPolicyBinding Tests

func TestNewMutatingAdmissionPolicyBindingExtractor(t *testing.T) {
	e := NewMutatingAdmissionPolicyBindingExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "POLICYNAME", columns[1].Name)
	assert.Equal(t, "PARAMREF", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestMutatingAdmissionPolicyBindingExtractor_Extract(t *testing.T) {
	e := NewMutatingAdmissionPolicyBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "add-sidecar-binding",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"policyName": "add-sidecar",
			"paramRef": map[string]any{
				"name":      "sidecar-config",
				"namespace": "istio-system",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "add-sidecar-binding", result.Cells[0])
	assert.Equal(t, "add-sidecar", result.Cells[1])
	assert.Equal(t, "istio-system/sidecar-config", result.Cells[2])
}

func TestMutatingAdmissionPolicyBindingExtractor_Extract_NoParamRef(t *testing.T) {
	e := NewMutatingAdmissionPolicyBindingExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "simple-mutation-binding",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"policyName": "simple-mutation",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "simple-mutation", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[2])
}

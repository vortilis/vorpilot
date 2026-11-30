// networkpolicy_test.go provides unit tests for buildNetworkPolicyStructuredData().
//
// Tests cover all StructuredData fields: policyTypes, isSelectAll, hasIngressRules, hasEgressRules.
// Existing NetworkPolicy cell-extraction tests remain in networking_test.go.
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNetworkPolicyExtractor_buildNetworkPolicyStructuredData(t *testing.T) {
	e := NewNetworkPolicyExtractor()
	now := time.Now()

	t.Run("default-deny ingress", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{
				"name":              "deny-ingress",
				"creationTimestamp": now.Format(time.RFC3339),
				"labels":            map[string]any{"role": "firewall"},
			},
			"spec": map[string]any{
				"podSelector": map[string]any{},
				"policyTypes": []any{"Ingress"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)

		// base fields preserved
		labels, ok := result.StructuredData["labels"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "firewall", labels["role"])
		_, hasTS := result.StructuredData["creationTimestamp"]
		assert.True(t, hasTS)

		// policy fields
		pt, ok := result.StructuredData["policyTypes"].([]any)
		require.True(t, ok)
		assert.Equal(t, []any{"Ingress"}, pt)
		assert.Equal(t, true, result.StructuredData["isSelectAll"])
		assert.Equal(t, false, result.StructuredData["hasIngressRules"])
		assert.Equal(t, false, result.StructuredData["hasEgressRules"])
	})

	t.Run("default-deny egress", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "deny-egress"},
			"spec": map[string]any{
				"podSelector": map[string]any{},
				"policyTypes": []any{"Egress"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		pt := result.StructuredData["policyTypes"].([]any)
		assert.Equal(t, []any{"Egress"}, pt)
		assert.Equal(t, true, result.StructuredData["isSelectAll"])
		assert.Equal(t, false, result.StructuredData["hasIngressRules"])
		assert.Equal(t, false, result.StructuredData["hasEgressRules"])
	})

	t.Run("default-deny both", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "deny-both"},
			"spec": map[string]any{
				"podSelector": map[string]any{},
				"policyTypes": []any{"Ingress", "Egress"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		assert.Equal(t, false, result.StructuredData["hasIngressRules"])
		assert.Equal(t, false, result.StructuredData["hasEgressRules"])
	})

	t.Run("allow-all ingress", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "allow-all"},
			"spec": map[string]any{
				"podSelector": map[string]any{},
				"policyTypes": []any{"Ingress"},
				"ingress":     []any{map[string]any{}},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		assert.Equal(t, true, result.StructuredData["hasIngressRules"])
	})

	t.Run("targeted policy", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "targeted"},
			"spec": map[string]any{
				"podSelector": map[string]any{
					"matchLabels": map[string]any{"app": "web"},
				},
				"policyTypes": []any{"Ingress"},
				"ingress": []any{
					map[string]any{
						"from": []any{
							map[string]any{
								"podSelector": map[string]any{
									"matchLabels": map[string]any{"role": "api"},
								},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		assert.Equal(t, false, result.StructuredData["isSelectAll"])
		assert.Equal(t, true, result.StructuredData["hasIngressRules"])
	})

	t.Run("matchExpressions only", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "expr-only"},
			"spec": map[string]any{
				"podSelector": map[string]any{
					"matchExpressions": []any{
						map[string]any{
							"key":      "tier",
							"operator": "In",
							"values":   []any{"frontend", "backend"},
						},
					},
				},
				"policyTypes": []any{"Ingress"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		assert.Equal(t, false, result.StructuredData["isSelectAll"])
	})

	t.Run("both matchLabels and matchExpressions", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "both-selectors"},
			"spec": map[string]any{
				"podSelector": map[string]any{
					"matchLabels": map[string]any{"app": "web"},
					"matchExpressions": []any{
						map[string]any{
							"key":      "env",
							"operator": "In",
							"values":   []any{"prod"},
						},
					},
				},
				"policyTypes": []any{"Ingress"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		assert.Equal(t, false, result.StructuredData["isSelectAll"])
	})

	t.Run("empty podSelector {}", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "empty-selector"},
			"spec": map[string]any{
				"podSelector": map[string]any{},
				"policyTypes": []any{"Ingress"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		assert.Equal(t, true, result.StructuredData["isSelectAll"])
	})

	t.Run("missing podSelector", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "no-selector"},
			"spec": map[string]any{
				"policyTypes": []any{"Ingress"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		assert.Equal(t, true, result.StructuredData["isSelectAll"])
	})

	t.Run("missing spec", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{
				"name":              "no-spec",
				"creationTimestamp": now.Format(time.RFC3339),
				"labels":            map[string]any{"env": "test"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		// base fields present
		_, hasLabels := result.StructuredData["labels"]
		assert.True(t, hasLabels)
		// no policy fields
		_, hasPT := result.StructuredData["policyTypes"]
		assert.False(t, hasPT)
		_, hasISA := result.StructuredData["isSelectAll"]
		assert.False(t, hasISA)
	})

	t.Run("no policyTypes field", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "no-pt"},
			"spec": map[string]any{
				"podSelector": map[string]any{},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		_, hasPT := result.StructuredData["policyTypes"]
		assert.False(t, hasPT, "policyTypes should be absent when not in spec")
		// other fields still present
		assert.Equal(t, true, result.StructuredData["isSelectAll"])
		assert.Equal(t, false, result.StructuredData["hasIngressRules"])
	})

	t.Run("no policyTypes + rules present", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "rules-no-pt"},
			"spec": map[string]any{
				"podSelector": map[string]any{},
				"ingress": []any{
					map[string]any{
						"from": []any{
							map[string]any{
								"podSelector": map[string]any{},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		_, hasPT := result.StructuredData["policyTypes"]
		assert.False(t, hasPT)
		assert.Equal(t, true, result.StructuredData["hasIngressRules"])
		assert.Equal(t, false, result.StructuredData["hasEgressRules"])
	})

	t.Run("no metadata", func(t *testing.T) {
		obj := map[string]any{
			"spec": map[string]any{
				"podSelector": map[string]any{},
				"policyTypes": []any{"Ingress"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		// policy fields present even without metadata
		assert.Equal(t, true, result.StructuredData["isSelectAll"])
		pt := result.StructuredData["policyTypes"].([]any)
		assert.Equal(t, []any{"Ingress"}, pt)
	})
}

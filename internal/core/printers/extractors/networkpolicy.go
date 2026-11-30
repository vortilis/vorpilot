// networkpolicy.go provides cell extractor for Kubernetes NetworkPolicies.
//
// Columns match kubectl get networkpolicies output:
// - NAME, POD-SELECTOR, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// NetworkPolicyExtractor extracts cells from networking.k8s.io/v1 NetworkPolicy objects.
type NetworkPolicyExtractor struct {
	columns []printers.ColumnDef
}

// NewNetworkPolicyExtractor creates a new NetworkPolicyExtractor.
func NewNetworkPolicyExtractor() *NetworkPolicyExtractor {
	return &NetworkPolicyExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the network policy",
				Priority:    0,
			},
			{
				Name:        "POD-SELECTOR",
				Type:        "string",
				Format:      "",
				Description: "Pod selector labels",
				Priority:    0,
			},
			{
				Name:        "AGE",
				Type:        "string",
				Format:      "date-time",
				Description: "Time since creation",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for NetworkPolicy.
func (n *NetworkPolicyExtractor) Columns() []printers.ColumnDef {
	return n.columns
}

// Extract extracts cell values from a NetworkPolicy object.
func (n *NetworkPolicyExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(n.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// POD-SELECTOR
	cells[1] = n.extractPodSelector(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    n.buildNetworkPolicyStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// buildNetworkPolicyStructuredData returns labels + timestamps + policy-specific fields.
// Uses BuildStructuredData as base, then adds NetworkPolicy-specific fields.
//
// isSelectAll semantics: true when podSelector is empty ({}) or absent.
// Per K8s spec, an absent podSelector means "select all pods in namespace" —
// same as empty {}. This is intentional, not a bug.
func (n *NetworkPolicyExtractor) buildNetworkPolicyStructuredData(obj map[string]any) map[string]any {
	result := BuildStructuredData(obj)

	spec, _ := obj["spec"].(map[string]any)
	if spec == nil {
		return result
	}

	if result == nil {
		result = map[string]any{}
	}

	// policyTypes — []any from K8s JSON is already structpb-compatible
	if pt, ok := spec["policyTypes"].([]any); ok && len(pt) > 0 {
		result["policyTypes"] = pt
	}

	// isSelectAll — empty or absent podSelector means applies to all pods in namespace
	podSelector, _ := spec["podSelector"].(map[string]any)
	matchLabels, _ := podSelector["matchLabels"].(map[string]any)
	matchExpressions, _ := podSelector["matchExpressions"].([]any)
	result["isSelectAll"] = len(matchLabels) == 0 && len(matchExpressions) == 0

	// hasIngressRules / hasEgressRules — for default-deny detection
	ingress, _ := spec["ingress"].([]any)
	egress, _ := spec["egress"].([]any)
	result["hasIngressRules"] = len(ingress) > 0
	result["hasEgressRules"] = len(egress) > 0

	return result
}

// extractPodSelector extracts pod selector from spec.
func (n *NetworkPolicyExtractor) extractPodSelector(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "<all>" // Default to all pods
	}

	podSelector, ok := spec["podSelector"].(map[string]any)
	if !ok {
		return "<all>"
	}

	// Empty podSelector means all pods
	matchLabels, ok := podSelector["matchLabels"].(map[string]any)
	if !ok || len(matchLabels) == 0 {
		// Check matchExpressions
		matchExpressions, ok := podSelector["matchExpressions"].([]any)
		if !ok || len(matchExpressions) == 0 {
			return "<all>"
		}
		return n.formatMatchExpressions(matchExpressions)
	}

	return n.formatMatchLabels(matchLabels)
}

// formatMatchLabels formats matchLabels as "key1=value1,key2=value2".
func (n *NetworkPolicyExtractor) formatMatchLabels(labels map[string]any) string {
	if len(labels) == 0 {
		return "<all>"
	}

	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(labels))
	for _, k := range keys {
		v, _ := labels[k].(string)
		parts = append(parts, k+"="+v)
	}

	return strings.Join(parts, ",")
}

// formatMatchExpressions formats matchExpressions as simplified string.
func (n *NetworkPolicyExtractor) formatMatchExpressions(expressions []any) string {
	if len(expressions) == 0 {
		return "<all>"
	}

	var parts []string
	for _, expr := range expressions {
		exp, ok := expr.(map[string]any)
		if !ok {
			continue
		}

		key, _ := exp["key"].(string)
		operator, _ := exp["operator"].(string)
		values, _ := exp["values"].([]any)

		if key == "" || operator == "" {
			continue
		}

		var valStr string
		if len(values) > 0 {
			valParts := make([]string, 0, len(values))
			for _, v := range values {
				if s, ok := v.(string); ok {
					valParts = append(valParts, s)
				}
			}
			valStr = strings.Join(valParts, ",")
		}

		switch operator {
		case "In":
			parts = append(parts, key+" in ("+valStr+")")
		case "NotIn":
			parts = append(parts, key+" notin ("+valStr+")")
		case "Exists":
			parts = append(parts, key)
		case "DoesNotExist":
			parts = append(parts, "!"+key)
		}
	}

	if len(parts) == 0 {
		return "<all>"
	}

	return strings.Join(parts, ",")
}

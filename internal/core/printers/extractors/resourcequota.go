// resourcequota.go provides cell extractor for Kubernetes ResourceQuotas.
//
// Columns match kubectl get resourcequotas output:
// - NAME, AGE, REQUEST, LIMIT (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// ResourceQuotaExtractor extracts cells from core/v1 ResourceQuota objects.
type ResourceQuotaExtractor struct {
	columns []printers.ColumnDef
}

// NewResourceQuotaExtractor creates a new ResourceQuotaExtractor.
func NewResourceQuotaExtractor() *ResourceQuotaExtractor {
	return &ResourceQuotaExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the resource quota",
				Priority:    0,
			},
			{
				Name:        "AGE",
				Type:        "string",
				Format:      "date-time",
				Description: "Time since creation",
				Priority:    0,
			},
			{
				Name:        "REQUEST",
				Type:        "string",
				Format:      "",
				Description: "Request quotas (used/hard)",
				Priority:    0,
			},
			{
				Name:        "LIMIT",
				Type:        "string",
				Format:      "",
				Description: "Limit quotas (used/hard)",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for ResourceQuota.
func (r *ResourceQuotaExtractor) Columns() []printers.ColumnDef {
	return r.columns
}

// Extract extracts cell values from a ResourceQuota object.
func (r *ResourceQuotaExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(r.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// AGE
	cells[1] = ExtractAge(obj)

	// REQUEST and LIMIT
	cells[2], cells[3] = r.extractQuotaSummary(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractQuotaSummary extracts request and limit quotas as formatted strings.
func (r *ResourceQuotaExtractor) extractQuotaSummary(obj map[string]any) (request, limit string) {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return NoneValue, NoneValue
	}

	hard, hasHard := status["hard"].(map[string]any)
	used, hasUsed := status["used"].(map[string]any)

	if !hasHard {
		return NoneValue, NoneValue
	}

	var requestParts []string
	var limitParts []string

	// Sort keys for consistent output
	keys := make([]string, 0, len(hard))
	for k := range hard {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, resource := range keys {
		hardVal, _ := hard[resource].(string)
		usedVal := "0"
		if hasUsed {
			if u, ok := used[resource].(string); ok {
				usedVal = u
			}
		}

		summary := fmt.Sprintf("%s: %s/%s", resource, usedVal, hardVal)

		if isLimitQuota(resource) {
			limitParts = append(limitParts, summary)
		} else {
			requestParts = append(requestParts, summary)
		}
	}

	return joinedOrNone(requestParts), joinedOrNone(limitParts)
}

func isLimitQuota(resource string) bool {
	return strings.Contains(resource, "limits") && !strings.Contains(resource, "requests")
}

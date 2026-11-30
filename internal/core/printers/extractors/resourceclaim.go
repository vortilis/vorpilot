// resourceclaim.go provides cell extractor for Kubernetes ResourceClaims.
//
// ResourceClaim belongs to Dynamic Resource Allocation (DRA; alpha 1.26, GA 1.34).
// It represents a request for resources like GPUs, FPGAs, etc.
//
// Columns match kubectl get resourceclaims output:
// - NAME, STATE, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// ResourceClaimExtractor extracts cells from resource.k8s.io ResourceClaim
// objects, v1alpha2 to v1 (the versions are registered in app/printers.go):
// every version keeps status.allocation and status.reservedFor.
type ResourceClaimExtractor struct {
	columns []printers.ColumnDef
}

// NewResourceClaimExtractor creates a new ResourceClaimExtractor.
func NewResourceClaimExtractor() *ResourceClaimExtractor {
	return &ResourceClaimExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the resource claim",
				Priority:    0,
			},
			{
				Name:        "STATE",
				Type:        "string",
				Format:      "",
				Description: "Current state (pending/allocated/reserved)",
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

// Columns returns the column definitions for ResourceClaim.
func (r *ResourceClaimExtractor) Columns() []printers.ColumnDef {
	return r.columns
}

// Extract extracts cell values from a ResourceClaim object.
func (r *ResourceClaimExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(r.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// STATE
	cells[1] = r.extractState(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractState summarizes the claim as kubectl's resourceClaimState does:
// "deleted" while it is being deleted, then "pending" without an allocation
// (unless deleted) or "allocated" plus "reserved" when a consumer holds it,
// joined by commas.
func (r *ResourceClaimExtractor) extractState(obj map[string]any) string {
	var states []string
	deleted := ExtractString(obj, "metadata", "deletionTimestamp") != ""
	if deleted {
		states = append(states, "deleted")
	}
	status, _ := obj["status"].(map[string]any)
	allocation, _ := status["allocation"].(map[string]any)
	if allocation == nil {
		if !deleted {
			states = append(states, "pending")
		}
		return strings.Join(states, ",")
	}
	states = append(states, "allocated")
	if reservedFor, _ := status["reservedFor"].([]any); len(reservedFor) > 0 {
		states = append(states, "reserved")
	}
	return strings.Join(states, ",")
}

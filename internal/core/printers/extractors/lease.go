// lease.go provides cell extractor for Kubernetes Leases.
//
// Leases are used for leader election and node heartbeats in Kubernetes.
// They are part of the coordination.k8s.io API group.
//
// Columns match kubectl get leases output:
// - NAME, HOLDER, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// LeaseExtractor extracts cells from coordination.k8s.io/v1 Lease objects.
type LeaseExtractor struct {
	columns []printers.ColumnDef
}

// NewLeaseExtractor creates a new LeaseExtractor.
func NewLeaseExtractor() *LeaseExtractor {
	return &LeaseExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the lease",
				Priority:    0,
			},
			{
				Name:        "HOLDER",
				Type:        "string",
				Format:      "",
				Description: "Current holder of the lease",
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

// Columns returns the column definitions for Lease.
func (l *LeaseExtractor) Columns() []printers.ColumnDef {
	return l.columns
}

// Extract extracts cell values from a Lease object.
func (l *LeaseExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(l.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// HOLDER
	cells[1] = l.extractHolder(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractHolder extracts the holder identity from spec.
func (l *LeaseExtractor) extractHolder(obj map[string]any) string {
	holder := ExtractString(obj, "spec", "holderIdentity")
	if holder == "" {
		return NoneValue
	}
	return holder
}

// namespace.go provides cell extractor for Kubernetes Namespaces.
//
// Columns match kubectl get namespaces output:
// - NAME, STATUS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// NamespaceExtractor extracts cells from core/v1 Namespace objects.
type NamespaceExtractor struct {
	columns []printers.ColumnDef
}

// NewNamespaceExtractor creates a new NamespaceExtractor.
func NewNamespaceExtractor() *NamespaceExtractor {
	return &NamespaceExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the namespace",
				Priority:    0,
			},
			{
				Name:        "STATUS",
				Type:        "string",
				Format:      "",
				Description: "Namespace phase (Active, Terminating)",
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

// Columns returns the column definitions for Namespace.
func (n *NamespaceExtractor) Columns() []printers.ColumnDef {
	return n.columns
}

// Extract extracts cell values from a Namespace object.
func (n *NamespaceExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(n.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// STATUS (phase)
	phase := ExtractString(obj, "status", "phase")
	if phase == "" {
		phase = "Active" // Default phase
	}
	cells[1] = phase

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

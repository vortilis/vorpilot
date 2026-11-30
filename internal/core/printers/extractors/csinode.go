// csinode.go provides cell extractor for Kubernetes CSINodes.
//
// Columns match kubectl get csinodes output:
// - NAME, DRIVERS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// CSINodeExtractor extracts cells from storage.k8s.io/v1 CSINode objects.
type CSINodeExtractor struct {
	columns []printers.ColumnDef
}

// NewCSINodeExtractor creates a new CSINodeExtractor.
func NewCSINodeExtractor() *CSINodeExtractor {
	return &CSINodeExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the CSI node (same as node name)",
				Priority:    0,
			},
			{
				Name:        "DRIVERS",
				Type:        "integer",
				Format:      "",
				Description: "Number of CSI drivers on this node",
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

// Columns returns the column definitions for CSINode.
func (c *CSINodeExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a CSINode object.
func (c *CSINodeExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// DRIVERS count
	cells[1] = c.extractDriverCount(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractDriverCount counts the number of CSI drivers on this node.
func (c *CSINodeExtractor) extractDriverCount(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "0"
	}

	drivers, ok := spec["drivers"].([]any)
	if !ok {
		return "0"
	}

	return FormatInt64(int64(len(drivers)))
}

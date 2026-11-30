// pdb.go provides cell extractor for Kubernetes PodDisruptionBudgets.
//
// Columns match kubectl get pdb output:
// - NAME, MIN AVAILABLE, MAX UNAVAILABLE, ALLOWED DISRUPTIONS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// PDBExtractor extracts cells from policy/v1 PodDisruptionBudget objects.
type PDBExtractor struct {
	columns []printers.ColumnDef
}

// NewPDBExtractor creates a new PDBExtractor.
func NewPDBExtractor() *PDBExtractor {
	return &PDBExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the PDB",
				Priority:    0,
			},
			{
				Name:        "MIN AVAILABLE",
				Type:        "string",
				Format:      "",
				Description: "Minimum available pods",
				Priority:    0,
			},
			{
				Name:        "MAX UNAVAILABLE",
				Type:        "string",
				Format:      "",
				Description: "Maximum unavailable pods",
				Priority:    0,
			},
			{
				Name:        "ALLOWED DISRUPTIONS",
				Type:        "integer",
				Format:      "",
				Description: "Number of allowed disruptions",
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

// Columns returns the column definitions for PodDisruptionBudget.
func (p *PDBExtractor) Columns() []printers.ColumnDef {
	return p.columns
}

// Extract extracts cell values from a PodDisruptionBudget object.
func (p *PDBExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(p.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// MIN AVAILABLE
	cells[1] = p.extractMinAvailable(obj)

	// MAX UNAVAILABLE
	cells[2] = p.extractMaxUnavailable(obj)

	// ALLOWED DISRUPTIONS
	allowedDisruptions := ExtractInt64(obj, "status", "disruptionsAllowed")
	cells[3] = FormatInt64(allowedDisruptions)

	// AGE
	cells[4] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractMinAvailable extracts minAvailable from spec.
// Can be an integer or percentage string.
func (p *PDBExtractor) extractMinAvailable(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "N/A"
	}

	minAvailable, ok := spec["minAvailable"]
	if !ok {
		return "N/A"
	}

	return p.formatIntOrString(minAvailable)
}

// extractMaxUnavailable extracts maxUnavailable from spec.
// Can be an integer or percentage string.
func (p *PDBExtractor) extractMaxUnavailable(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "N/A"
	}

	maxUnavailable, ok := spec["maxUnavailable"]
	if !ok {
		return "N/A"
	}

	return p.formatIntOrString(maxUnavailable)
}

// formatIntOrString formats a value that can be either int or string.
func (p *PDBExtractor) formatIntOrString(val any) string {
	if v, ok := val.(string); ok {
		return v
	}
	if n, ok := numberValue(val); ok {
		return FormatInt64(n)
	}
	return "N/A"
}

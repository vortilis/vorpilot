// runtimeclass.go provides cell extractor for Kubernetes RuntimeClasses.
//
// RuntimeClass defines a class of container runtime configurations that pods can use.
// Examples: gVisor, kata-containers, standard runc.
//
// Columns match kubectl get runtimeclasses output:
// - NAME, HANDLER, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// RuntimeClassExtractor extracts cells from node.k8s.io/v1 RuntimeClass objects.
type RuntimeClassExtractor struct {
	columns []printers.ColumnDef
}

// NewRuntimeClassExtractor creates a new RuntimeClassExtractor.
func NewRuntimeClassExtractor() *RuntimeClassExtractor {
	return &RuntimeClassExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the runtime class",
				Priority:    0,
			},
			{
				Name:        "HANDLER",
				Type:        "string",
				Format:      "",
				Description: "Handler name (CRI handler)",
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

// Columns returns the column definitions for RuntimeClass.
func (r *RuntimeClassExtractor) Columns() []printers.ColumnDef {
	return r.columns
}

// Extract extracts cell values from a RuntimeClass object.
func (r *RuntimeClassExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(r.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// HANDLER
	cells[1] = r.extractHandler(obj)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractHandler extracts the handler name.
func (r *RuntimeClassExtractor) extractHandler(obj map[string]any) string {
	handler, _ := obj["handler"].(string)
	if handler == "" {
		return NoneValue
	}
	return handler
}

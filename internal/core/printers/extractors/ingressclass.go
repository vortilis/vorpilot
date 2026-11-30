// ingressclass.go provides cell extractor for Kubernetes IngressClasses.
//
// Columns match kubectl get ingressclasses output:
// - NAME, CONTROLLER, PARAMETERS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// IngressClassExtractor extracts cells from networking.k8s.io/v1 IngressClass objects.
type IngressClassExtractor struct {
	columns []printers.ColumnDef
}

// NewIngressClassExtractor creates a new IngressClassExtractor.
func NewIngressClassExtractor() *IngressClassExtractor {
	return &IngressClassExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the ingress class",
				Priority:    0,
			},
			{
				Name:        "CONTROLLER",
				Type:        "string",
				Format:      "",
				Description: "Controller implementation",
				Priority:    0,
			},
			{
				Name:        "PARAMETERS",
				Type:        "string",
				Format:      "",
				Description: "Parameters reference",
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

// Columns returns the column definitions for IngressClass.
func (i *IngressClassExtractor) Columns() []printers.ColumnDef {
	return i.columns
}

// Extract extracts cell values from an IngressClass object.
func (i *IngressClassExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(i.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// CONTROLLER
	cells[1] = i.extractController(obj)

	// PARAMETERS
	cells[2] = i.extractParameters(obj)

	// AGE
	cells[3] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractController extracts the controller name from spec.
func (i *IngressClassExtractor) extractController(obj map[string]any) string {
	controller := ExtractString(obj, "spec", "controller")
	if controller == "" {
		return NoneValue
	}
	return controller
}

// extractParameters extracts parameters reference as "Kind.apiGroup/name" or "Kind/name".
func (i *IngressClassExtractor) extractParameters(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	params, ok := spec["parameters"].(map[string]any)
	if !ok {
		return NoneValue
	}

	kind, _ := params["kind"].(string)
	name, _ := params["name"].(string)
	apiGroup, _ := params["apiGroup"].(string)

	if kind == "" || name == "" {
		return NoneValue
	}

	if apiGroup != "" {
		return kind + "." + apiGroup + "/" + name
	}

	return kind + "/" + name
}

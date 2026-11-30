// flowschema.go provides cell extractor for Kubernetes FlowSchemas.
//
// FlowSchema is part of API Priority and Fairness (APF) for request classification.
// It matches incoming requests to a PriorityLevelConfiguration.
//
// Columns match kubectl get flowschemas output:
// - NAME, PRIORITYLEVEL, MATCHINGPRECEDENCE, DISTINGUISHERMETHOD, AGE, MISSINGPL (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// FlowSchemaExtractor extracts cells from flowcontrol.apiserver.k8s.io
// FlowSchema objects of every version registered in app/printers.go.
type FlowSchemaExtractor struct {
	columns []printers.ColumnDef
}

// NewFlowSchemaExtractor creates a new FlowSchemaExtractor.
func NewFlowSchemaExtractor() *FlowSchemaExtractor {
	return &FlowSchemaExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the flow schema",
				Priority:    0,
			},
			{
				Name:        "PRIORITYLEVEL",
				Type:        "string",
				Format:      "",
				Description: "Referenced priority level",
				Priority:    0,
			},
			{
				Name:        "MATCHINGPRECEDENCE",
				Type:        "integer",
				Format:      "",
				Description: "Matching precedence (lower = matched first)",
				Priority:    0,
			},
			{
				Name:        "DISTINGUISHERMETHOD",
				Type:        "string",
				Format:      "",
				Description: "Method for distinguishing flows (ByUser/ByNamespace)",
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
				Name:        "MISSINGPL",
				Type:        "string",
				Format:      "",
				Description: "Shows referenced PL name if missing",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for FlowSchema.
func (f *FlowSchemaExtractor) Columns() []printers.ColumnDef {
	return f.columns
}

// Extract extracts cell values from a FlowSchema object.
func (f *FlowSchemaExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(f.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// PRIORITYLEVEL
	cells[1] = f.extractPriorityLevel(obj)

	// MATCHINGPRECEDENCE
	cells[2] = f.extractMatchingPrecedence(obj)

	// DISTINGUISHERMETHOD
	cells[3] = f.extractDistinguisherMethod(obj)

	// AGE
	cells[4] = ExtractAge(obj)

	// MISSINGPL
	cells[5] = f.extractMissingPL(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractPriorityLevel extracts the referenced priority level name.
func (f *FlowSchemaExtractor) extractPriorityLevel(obj map[string]any) string {
	plRef := ExtractString(obj, "spec", "priorityLevelConfiguration", "name")
	if plRef == "" {
		return NoneValue
	}
	return plRef
}

// extractMatchingPrecedence extracts the matching precedence.
func (f *FlowSchemaExtractor) extractMatchingPrecedence(obj map[string]any) string {
	precedence := ExtractInt64(obj, "spec", "matchingPrecedence")
	return FormatInt64(precedence)
}

// extractDistinguisherMethod extracts the distinguisher method type.
func (f *FlowSchemaExtractor) extractDistinguisherMethod(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	dm, ok := spec["distinguisherMethod"].(map[string]any)
	if !ok {
		return NoneValue
	}

	dmType, _ := dm["type"].(string)
	if dmType == "" {
		return NoneValue
	}
	return dmType
}

// extractMissingPL checks status conditions for missing priority level.
func (f *FlowSchemaExtractor) extractMissingPL(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return ""
	}

	conditions, ok := status["conditions"].([]any)
	if !ok || len(conditions) == 0 {
		return ""
	}

	// Look for condition indicating missing PL
	for _, cond := range conditions {
		condition, ok := cond.(map[string]any)
		if !ok {
			continue
		}

		condType, _ := condition["type"].(string)
		condStatus, _ := condition["status"].(string)

		// If Dangling condition is True, the PL is missing
		if condType == "Dangling" && condStatus == "True" {
			// Return the referenced PL name
			return f.extractPriorityLevel(obj)
		}
	}

	return ""
}

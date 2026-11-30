// controllerrevision.go provides cell extractor for Kubernetes ControllerRevisions.
//
// Columns match kubectl get controllerrevisions output:
// - NAME, CONTROLLER, REVISION, AGE (default)
//
// ControllerRevision is used by StatefulSets and DaemonSets to manage pod templates.
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ControllerRevisionExtractor extracts cells from apps/v1 ControllerRevision objects.
type ControllerRevisionExtractor struct {
	columns []printers.ColumnDef
}

// NewControllerRevisionExtractor creates a new ControllerRevisionExtractor.
func NewControllerRevisionExtractor() *ControllerRevisionExtractor {
	return &ControllerRevisionExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the controller revision",
				Priority:    0,
			},
			{
				Name:        "CONTROLLER",
				Type:        "string",
				Format:      "",
				Description: "Owner controller (e.g., StatefulSet/name)",
				Priority:    0,
			},
			{
				Name:        "REVISION",
				Type:        "integer",
				Format:      "",
				Description: "Revision number",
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

// Columns returns the column definitions for ControllerRevision.
func (c *ControllerRevisionExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a ControllerRevision object.
func (c *ControllerRevisionExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// CONTROLLER (from ownerReferences)
	cells[1] = c.extractController(obj)

	// REVISION
	revision := ExtractInt64(obj, "revision")
	cells[2] = FormatInt64(revision)

	// AGE
	cells[3] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractController extracts the controller name from ownerReferences.
// Format: "Kind/name" (e.g., "StatefulSet/mysql", "DaemonSet/fluentd")
func (c *ControllerRevisionExtractor) extractController(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return NoneValue
	}

	ownerRefs, ok := metadata["ownerReferences"].([]any)
	if !ok || len(ownerRefs) == 0 {
		return NoneValue
	}

	// Find the controller owner reference
	for _, ref := range ownerRefs {
		ownerRef, ok := ref.(map[string]any)
		if !ok {
			continue
		}

		// Check if this is the controller
		controller, _ := ownerRef["controller"].(bool)
		if !controller {
			continue
		}

		kind, _ := ownerRef["kind"].(string)
		name, _ := ownerRef["name"].(string)

		if kind != "" && name != "" {
			return kind + "/" + name
		}
	}

	// Fallback: return first owner if no controller found
	firstRef, ok := ownerRefs[0].(map[string]any)
	if !ok {
		return NoneValue
	}

	kind, _ := firstRef["kind"].(string)
	name, _ := firstRef["name"].(string)

	if kind != "" && name != "" {
		return kind + "/" + name
	}

	return NoneValue
}

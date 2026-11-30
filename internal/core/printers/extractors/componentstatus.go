// componentstatus.go provides cell extractor for Kubernetes ComponentStatus.
//
// Columns match kubectl get componentstatuses output:
// - NAME, STATUS, MESSAGE, ERROR (default)
//
// Note: ComponentStatus is deprecated in K8s 1.19+ but still exists in some clusters.
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ComponentStatusExtractor extracts cells from core/v1 ComponentStatus objects.
type ComponentStatusExtractor struct {
	columns []printers.ColumnDef
}

// NewComponentStatusExtractor creates a new ComponentStatusExtractor.
func NewComponentStatusExtractor() *ComponentStatusExtractor {
	return &ComponentStatusExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the component",
				Priority:    0,
			},
			{
				Name:        "STATUS",
				Type:        "string",
				Format:      "",
				Description: "Component health status",
				Priority:    0,
			},
			{
				Name:        "MESSAGE",
				Type:        "string",
				Format:      "",
				Description: "Status message",
				Priority:    0,
			},
			{
				Name:        "ERROR",
				Type:        "string",
				Format:      "",
				Description: "Error message if unhealthy",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for ComponentStatus.
func (c *ComponentStatusExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a ComponentStatus object.
func (c *ComponentStatusExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// STATUS, MESSAGE, ERROR
	status, message, errMsg := c.extractConditions(obj)
	cells[1] = status
	cells[2] = message
	cells[3] = errMsg

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractConditions extracts status info from component conditions.
func (c *ComponentStatusExtractor) extractConditions(obj map[string]any) (status, message, errMsg string) {
	conditions, ok := obj["conditions"].([]any)
	if !ok || len(conditions) == 0 {
		return UnknownValue, NoneValue, NoneValue
	}

	// Find the Healthy condition
	for _, cond := range conditions {
		condition, ok := cond.(map[string]any)
		if !ok {
			continue
		}

		condType, _ := condition["type"].(string)
		if condType != "Healthy" {
			continue
		}

		condStatus, _ := condition["status"].(string)
		condMessage, _ := condition["message"].(string)
		condError, _ := condition["error"].(string)

		switch condStatus {
		case "True":
			status = "Healthy"
		case "False":
			status = "Unhealthy"
		default:
			status = "Unknown"
		}

		if condMessage == "" {
			message = NoneValue
		} else {
			message = condMessage
		}

		if condError == "" {
			errMsg = NoneValue
		} else {
			errMsg = condError
		}

		return status, message, errMsg
	}

	return UnknownValue, NoneValue, NoneValue
}

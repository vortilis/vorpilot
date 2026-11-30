// configmap.go provides cell extractor for Kubernetes ConfigMaps.
//
// Columns match kubectl get configmaps output:
// - NAME, DATA, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"

	"vortilis.com/vorpilot/internal/core/printers"
)

// ConfigMapExtractor extracts cells from core/v1 ConfigMap objects.
type ConfigMapExtractor struct {
	columns []printers.ColumnDef
}

// NewConfigMapExtractor creates a new ConfigMapExtractor.
func NewConfigMapExtractor() *ConfigMapExtractor {
	return &ConfigMapExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the configmap",
				Priority:    0,
			},
			{
				Name:        "DATA",
				Type:        "integer",
				Format:      "",
				Description: "Number of data entries",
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

// Columns returns the column definitions for ConfigMap.
func (c *ConfigMapExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a ConfigMap object.
func (c *ConfigMapExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// DATA (count)
	dataCount := 0
	if data, ok := obj["data"].(map[string]any); ok {
		dataCount = len(data)
	}
	if binaryData, ok := obj["binaryData"].(map[string]any); ok {
		dataCount += len(binaryData)
	}
	cells[1] = fmt.Sprintf("%d", dataCount)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

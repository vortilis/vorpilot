// csistoragecapacity.go provides cell extractor for Kubernetes CSIStorageCapacities.
//
// Columns match kubectl get csistoragecapacities output:
// - NAME, STORAGECLASS, CAPACITY (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// CSIStorageCapacityExtractor extracts cells from storage.k8s.io/v1 CSIStorageCapacity objects.
type CSIStorageCapacityExtractor struct {
	columns []printers.ColumnDef
}

// NewCSIStorageCapacityExtractor creates a new CSIStorageCapacityExtractor.
func NewCSIStorageCapacityExtractor() *CSIStorageCapacityExtractor {
	return &CSIStorageCapacityExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the CSI storage capacity",
				Priority:    0,
			},
			{
				Name:        "STORAGECLASS",
				Type:        "string",
				Format:      "",
				Description: "Storage class name",
				Priority:    0,
			},
			{
				Name:        "CAPACITY",
				Type:        "string",
				Format:      "",
				Description: "Available capacity",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for CSIStorageCapacity.
func (c *CSIStorageCapacityExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a CSIStorageCapacity object.
func (c *CSIStorageCapacityExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// STORAGECLASS
	storageClassName, _ := obj["storageClassName"].(string)
	if storageClassName == "" {
		storageClassName = NoneValue
	}
	cells[1] = storageClassName

	// CAPACITY
	capacity, _ := obj["capacity"].(string)
	if capacity == "" {
		capacity = NoneValue
	}
	cells[2] = capacity

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

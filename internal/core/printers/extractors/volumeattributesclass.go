// volumeattributesclass.go provides cell extractor for Kubernetes VolumeAttributesClasses.
//
// VolumeAttributesClass (alpha 1.29, beta 1.31, GA 1.34) holds volume attributes.
//
// Columns match kubectl get volumeattributesclasses output:
// - NAME, DRIVERNAME, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// VolumeAttributesClassExtractor extracts cells from storage.k8s.io
// VolumeAttributesClass objects of every version registered in app/printers.go.
type VolumeAttributesClassExtractor struct {
	columns []printers.ColumnDef
}

// NewVolumeAttributesClassExtractor creates a new VolumeAttributesClassExtractor.
func NewVolumeAttributesClassExtractor() *VolumeAttributesClassExtractor {
	return &VolumeAttributesClassExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the volume attributes class",
				Priority:    0,
			},
			{
				Name:        "DRIVERNAME",
				Type:        "string",
				Format:      "",
				Description: "CSI driver name",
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

// Columns returns the column definitions for VolumeAttributesClass.
func (v *VolumeAttributesClassExtractor) Columns() []printers.ColumnDef {
	return v.columns
}

// Extract extracts cell values from a VolumeAttributesClass object.
func (v *VolumeAttributesClassExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(v.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// DRIVERNAME
	driverName, _ := obj["driverName"].(string)
	if driverName == "" {
		driverName = NoneValue
	}
	cells[1] = driverName

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

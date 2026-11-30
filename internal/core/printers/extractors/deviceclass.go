// deviceclass.go provides cell extractor for Kubernetes DeviceClasses.
//
// DeviceClass belongs to Dynamic Resource Allocation (DRA; alpha 1.31, GA 1.34).
// It defines a class of devices that can be requested by pods.
//
// Columns match kubectl get deviceclasses output:
// - NAME, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// DeviceClassExtractor extracts cells from resource.k8s.io DeviceClass objects
// of every version registered in app/printers.go.
type DeviceClassExtractor struct {
	columns []printers.ColumnDef
}

// NewDeviceClassExtractor creates a new DeviceClassExtractor.
func NewDeviceClassExtractor() *DeviceClassExtractor {
	return &DeviceClassExtractor{columns: nameAgeColumns("Name of the device class")}
}

// Columns returns the column definitions for DeviceClass.
func (d *DeviceClassExtractor) Columns() []printers.ColumnDef {
	return d.columns
}

// Extract extracts cell values from a DeviceClass object.
func (d *DeviceClassExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	return extractNameAge(obj)
}

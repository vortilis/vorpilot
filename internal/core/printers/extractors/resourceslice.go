// resourceslice.go provides cell extractor for Kubernetes ResourceSlices.
//
// ResourceSlice belongs to Dynamic Resource Allocation (DRA; alpha 1.31, GA 1.34).
// It represents a slice of resources available on a node (replaces ResourceClass/PodSchedulingContext).
//
// Columns match kubectl get resourceslices output (1.37: Node, Driver, Pool):
// - NAME, NODENAME, DRIVER, POOL, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ResourceSliceExtractor extracts cells from resource.k8s.io ResourceSlice
// objects, v1alpha3 to v1 (the versions are registered in app/printers.go).
type ResourceSliceExtractor struct {
	columns []printers.ColumnDef
}

// NewResourceSliceExtractor creates a new ResourceSliceExtractor.
func NewResourceSliceExtractor() *ResourceSliceExtractor {
	return &ResourceSliceExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the resource slice",
				Priority:    0,
			},
			{
				Name:        "NODENAME",
				Type:        "string",
				Format:      "",
				Description: "Node name where resources are available",
				Priority:    0,
			},
			{
				Name:        "DRIVER",
				Type:        "string",
				Format:      "",
				Description: "Driver managing these resources",
				Priority:    0,
			},
			{
				Name:        "POOL",
				Type:        "string",
				Format:      "",
				Description: "Resource pool the slice belongs to",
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

// Columns returns the column definitions for ResourceSlice.
func (r *ResourceSliceExtractor) Columns() []printers.ColumnDef {
	return r.columns
}

// Extract extracts cell values from a ResourceSlice object.
func (r *ResourceSliceExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(r.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// NODENAME
	cells[1] = r.extractNodeName(obj)

	// DRIVER
	cells[2] = r.extractDriver(obj)

	// POOL
	cells[3] = r.extractPool(obj)

	// AGE
	cells[4] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractNodeName extracts the node name from spec.
func (r *ResourceSliceExtractor) extractNodeName(obj map[string]any) string {
	nodeName := ExtractString(obj, "spec", "nodeName")
	if nodeName == "" {
		// Try nodeSelector for all-nodes slices
		return NoneValue
	}
	return nodeName
}

// extractDriver extracts the driver name from spec.
func (r *ResourceSliceExtractor) extractDriver(obj map[string]any) string {
	driver := ExtractString(obj, "spec", "driver")
	if driver == "" {
		return NoneValue
	}
	return driver
}

// extractPool extracts the pool name from spec.pool.
func (r *ResourceSliceExtractor) extractPool(obj map[string]any) string {
	pool := ExtractString(obj, "spec", "pool", "name")
	if pool == "" {
		return NoneValue
	}
	return pool
}

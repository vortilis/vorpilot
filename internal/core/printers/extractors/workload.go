// workload.go provides cell extractor for Kubernetes Workloads.
//
// Workload is a generic resource type that may represent various workload kinds.
// This is a simple extractor for basic workload information.
//
// Columns:
// - NAME, AGE (default)
//
// Reference: Generic workload representation
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// WorkloadExtractor extracts cells from generic Workload objects.
type WorkloadExtractor struct {
	columns []printers.ColumnDef
}

// NewWorkloadExtractor creates a new WorkloadExtractor.
func NewWorkloadExtractor() *WorkloadExtractor {
	return &WorkloadExtractor{columns: nameAgeColumns("Name of the workload")}
}

// Columns returns the column definitions for Workload.
func (w *WorkloadExtractor) Columns() []printers.ColumnDef {
	return w.columns
}

// Extract extracts cell values from a Workload object.
func (w *WorkloadExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	return extractNameAge(obj)
}

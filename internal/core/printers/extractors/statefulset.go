// statefulset.go provides cell extractor for Kubernetes StatefulSets.
//
// Columns match kubectl get statefulsets output:
// - NAME, READY, AGE (default)
// - CONTAINERS, IMAGES (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// StatefulSetExtractor extracts cells from apps/v1 StatefulSet objects.
type StatefulSetExtractor struct {
	columns []printers.ColumnDef
}

// NewStatefulSetExtractor creates a new StatefulSetExtractor.
func NewStatefulSetExtractor() *StatefulSetExtractor {
	return &StatefulSetExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the statefulset",
				Priority:    0,
			},
			{
				Name:        "READY",
				Type:        "string",
				Format:      "",
				Description: "Number of ready replicas / desired replicas",
				Priority:    0,
			},
			{
				Name:        "AGE",
				Type:        "string",
				Format:      "date-time",
				Description: "Time since creation",
				Priority:    0,
			},
			// Wide columns (priority > 0)
			{
				Name:        "CONTAINERS",
				Type:        "string",
				Format:      "",
				Description: "Container names",
				Priority:    1,
			},
			{
				Name:        "IMAGES",
				Type:        "string",
				Format:      "",
				Description: "Container images",
				Priority:    1,
			},
		},
	}
}

// Columns returns the column definitions for StatefulSet.
func (s *StatefulSetExtractor) Columns() []printers.ColumnDef {
	return s.columns
}

// Extract extracts cell values from a StatefulSet object.
func (s *StatefulSetExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(s.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// READY: readyReplicas/replicas
	replicas := ExtractInt64(obj, "spec", "replicas")
	readyReplicas := ExtractInt64(obj, "status", "readyReplicas")
	cells[1] = FormatReplicas(readyReplicas, replicas)

	// AGE
	cells[2] = ExtractAge(obj)

	// CONTAINERS (wide)
	cells[3] = ExtractContainerNames(obj)

	// IMAGES (wide)
	cells[4] = ExtractContainerImages(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// replicaset.go provides cell extractor for Kubernetes ReplicaSets.
//
// Columns match kubectl get replicasets output:
// - NAME, DESIRED, CURRENT, READY, AGE (default)
// - CONTAINERS, IMAGES, SELECTOR (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ReplicaSetExtractor extracts cells from apps/v1 ReplicaSet objects.
type ReplicaSetExtractor struct {
	columns []printers.ColumnDef
}

// NewReplicaSetExtractor creates a new ReplicaSetExtractor.
func NewReplicaSetExtractor() *ReplicaSetExtractor {
	return &ReplicaSetExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the replicaset",
				Priority:    0,
			},
			{
				Name:        "DESIRED",
				Type:        "integer",
				Format:      "",
				Description: "Number of desired replicas",
				Priority:    0,
			},
			{
				Name:        "CURRENT",
				Type:        "integer",
				Format:      "",
				Description: "Number of current replicas",
				Priority:    0,
			},
			{
				Name:        "READY",
				Type:        "integer",
				Format:      "",
				Description: "Number of ready replicas",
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
			{
				Name:        "SELECTOR",
				Type:        "string",
				Format:      "",
				Description: "Label selector",
				Priority:    1,
			},
		},
	}
}

// Columns returns the column definitions for ReplicaSet.
func (r *ReplicaSetExtractor) Columns() []printers.ColumnDef {
	return r.columns
}

// Extract extracts cell values from a ReplicaSet object.
func (r *ReplicaSetExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(r.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// DESIRED: spec.replicas
	desired := ExtractInt64(obj, "spec", "replicas")
	cells[1] = FormatInt64(desired)

	// CURRENT: status.replicas
	current := ExtractInt64(obj, "status", "replicas")
	cells[2] = FormatInt64(current)

	// READY: status.readyReplicas
	ready := ExtractInt64(obj, "status", "readyReplicas")
	cells[3] = FormatInt64(ready)

	// AGE
	cells[4] = ExtractAge(obj)

	// CONTAINERS (wide)
	cells[5] = ExtractContainerNames(obj)

	// IMAGES (wide)
	cells[6] = ExtractContainerImages(obj)

	// SELECTOR (wide)
	cells[7] = ExtractSelector(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil, // ReplicaSets don't have custom resources
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

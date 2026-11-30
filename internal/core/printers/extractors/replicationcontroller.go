// replicationcontroller.go provides cell extractor for Kubernetes ReplicationControllers.
//
// Columns match kubectl get rc output:
// - NAME, DESIRED, CURRENT, READY, AGE (default)
// - CONTAINERS, IMAGES, SELECTOR (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ReplicationControllerExtractor extracts cells from core/v1 ReplicationController objects.
type ReplicationControllerExtractor struct {
	columns []printers.ColumnDef
}

// NewReplicationControllerExtractor creates a new ReplicationControllerExtractor.
func NewReplicationControllerExtractor() *ReplicationControllerExtractor {
	return &ReplicationControllerExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the replication controller",
				Priority:    0,
			},
			{
				Name:        "DESIRED",
				Type:        "integer",
				Format:      "",
				Description: "Desired number of replicas",
				Priority:    0,
			},
			{
				Name:        "CURRENT",
				Type:        "integer",
				Format:      "",
				Description: "Current number of replicas",
				Priority:    0,
			},
			{
				Name:        "READY",
				Type:        "integer",
				Format:      "",
				Description: "Ready replicas",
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

// Columns returns the column definitions for ReplicationController.
func (r *ReplicationControllerExtractor) Columns() []printers.ColumnDef {
	return r.columns
}

// Extract extracts cell values from a ReplicationController object.
func (r *ReplicationControllerExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(r.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// DESIRED
	replicas := ExtractInt64(obj, "spec", "replicas")
	cells[1] = FormatInt64(replicas)

	// CURRENT
	currentReplicas := ExtractInt64(obj, "status", "replicas")
	cells[2] = FormatInt64(currentReplicas)

	// READY
	readyReplicas := ExtractInt64(obj, "status", "readyReplicas")
	cells[3] = FormatInt64(readyReplicas)

	// AGE
	cells[4] = ExtractAge(obj)

	// CONTAINERS (wide)
	cells[5] = r.extractContainerNames(obj)

	// IMAGES (wide)
	cells[6] = r.extractContainerImages(obj)

	// SELECTOR (wide)
	cells[7] = r.extractSelector(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractContainerNames extracts container names from RC spec.
func (r *ReplicationControllerExtractor) extractContainerNames(obj map[string]any) string {
	// RC uses .spec.template.spec.containers
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}
	template, ok := spec["template"].(map[string]any)
	if !ok {
		return NoneValue
	}
	return ExtractContainerNames(template)
}

// extractContainerImages extracts container images from RC spec.
func (r *ReplicationControllerExtractor) extractContainerImages(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}
	template, ok := spec["template"].(map[string]any)
	if !ok {
		return NoneValue
	}
	return ExtractContainerImages(template)
}

// extractSelector extracts selector from RC spec.
func (r *ReplicationControllerExtractor) extractSelector(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	selector, ok := spec["selector"].(map[string]any)
	if !ok || len(selector) == 0 {
		return NoneValue
	}

	return formatLabels(selector)
}

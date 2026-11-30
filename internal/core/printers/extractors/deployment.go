// deployment.go provides cell extractor for Kubernetes Deployments.
//
// Columns match kubectl get deployments output:
// - NAME, READY, UP-TO-DATE, AVAILABLE, AGE (default)
// - CONTAINERS, IMAGES, SELECTOR (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// DeploymentExtractor extracts cells from apps/v1 Deployment objects.
type DeploymentExtractor struct {
	columns []printers.ColumnDef
}

// NewDeploymentExtractor creates a new DeploymentExtractor.
func NewDeploymentExtractor() *DeploymentExtractor {
	return &DeploymentExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the deployment",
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
				Name:        "UP-TO-DATE",
				Type:        "integer",
				Format:      "",
				Description: "Number of updated replicas",
				Priority:    0,
			},
			{
				Name:        "AVAILABLE",
				Type:        "integer",
				Format:      "",
				Description: "Number of available replicas",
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

// Columns returns the column definitions for Deployment.
func (d *DeploymentExtractor) Columns() []printers.ColumnDef {
	return d.columns
}

// Extract extracts cell values from a Deployment object.
func (d *DeploymentExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(d.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// READY: readyReplicas/replicas
	replicas := ExtractInt64(obj, "spec", "replicas")
	readyReplicas := ExtractInt64(obj, "status", "readyReplicas")
	cells[1] = FormatReplicas(readyReplicas, replicas)

	// UP-TO-DATE
	updatedReplicas := ExtractInt64(obj, "status", "updatedReplicas")
	cells[2] = FormatInt64(updatedReplicas)

	// AVAILABLE
	availableReplicas := ExtractInt64(obj, "status", "availableReplicas")
	cells[3] = FormatInt64(availableReplicas)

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
		CustomResources:   nil, // Deployments don't have custom resources
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

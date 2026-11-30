// podtemplate.go provides cell extractor for Kubernetes PodTemplates.
//
// Columns match kubectl get podtemplates output:
// - NAME, CONTAINERS, IMAGES, POD-LABELS (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// PodTemplateExtractor extracts cells from core/v1 PodTemplate objects.
type PodTemplateExtractor struct {
	columns []printers.ColumnDef
}

// NewPodTemplateExtractor creates a new PodTemplateExtractor.
func NewPodTemplateExtractor() *PodTemplateExtractor {
	return &PodTemplateExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the pod template",
				Priority:    0,
			},
			{
				Name:        "CONTAINERS",
				Type:        "string",
				Format:      "",
				Description: "Container names",
				Priority:    0,
			},
			{
				Name:        "IMAGES",
				Type:        "string",
				Format:      "",
				Description: "Container images",
				Priority:    0,
			},
			{
				Name:        "POD-LABELS",
				Type:        "string",
				Format:      "",
				Description: "Pod template labels",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for PodTemplate.
func (p *PodTemplateExtractor) Columns() []printers.ColumnDef {
	return p.columns
}

// Extract extracts cell values from a PodTemplate object.
func (p *PodTemplateExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(p.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// Get template
	template, ok := obj["template"].(map[string]any)
	if !ok {
		cells[1] = NoneValue
		cells[2] = NoneValue
		cells[3] = NoneValue
		return printers.ExtractionResult{
			Cells:             cells,
			CustomResources:   nil,
			StructuredData:    BuildStructuredData(obj),
			CreationTimestamp: ExtractCreationTimestamp(obj),
		}
	}

	// CONTAINERS
	cells[1] = ExtractContainerNames(template)

	// IMAGES
	cells[2] = ExtractContainerImages(template)

	// POD-LABELS
	cells[3] = p.extractPodLabels(template)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractPodLabels extracts labels from pod template metadata.
func (p *PodTemplateExtractor) extractPodLabels(template map[string]any) string {
	metadata, ok := template["metadata"].(map[string]any)
	if !ok {
		return NoneValue
	}

	labels, ok := metadata["labels"].(map[string]any)
	if !ok || len(labels) == 0 {
		return NoneValue
	}

	return formatLabels(labels)
}

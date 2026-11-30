// volumeattachment.go provides cell extractor for Kubernetes VolumeAttachments.
//
// Columns match kubectl get volumeattachments output:
// - NAME, ATTACHER, PV, NODE, ATTACHED, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// VolumeAttachmentExtractor extracts cells from storage.k8s.io/v1 VolumeAttachment objects.
type VolumeAttachmentExtractor struct {
	columns []printers.ColumnDef
}

// NewVolumeAttachmentExtractor creates a new VolumeAttachmentExtractor.
func NewVolumeAttachmentExtractor() *VolumeAttachmentExtractor {
	return &VolumeAttachmentExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the volume attachment",
				Priority:    0,
			},
			{
				Name:        "ATTACHER",
				Type:        "string",
				Format:      "",
				Description: "CSI driver name",
				Priority:    0,
			},
			{
				Name:        "PV",
				Type:        "string",
				Format:      "",
				Description: "PersistentVolume name",
				Priority:    0,
			},
			{
				Name:        "NODE",
				Type:        "string",
				Format:      "",
				Description: "Node name",
				Priority:    0,
			},
			{
				Name:        "ATTACHED",
				Type:        "string",
				Format:      "",
				Description: "Whether volume is attached",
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

// Columns returns the column definitions for VolumeAttachment.
func (v *VolumeAttachmentExtractor) Columns() []printers.ColumnDef {
	return v.columns
}

// Extract extracts cell values from a VolumeAttachment object.
func (v *VolumeAttachmentExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(v.columns))

	// NAME
	cells[0] = ExtractName(obj)

	spec, _ := obj["spec"].(map[string]any)

	// ATTACHER
	attacher, _ := spec["attacher"].(string)
	if attacher == "" {
		attacher = NoneValue
	}
	cells[1] = attacher

	// PV
	cells[2] = v.extractPV(spec)

	// NODE
	nodeName, _ := spec["nodeName"].(string)
	if nodeName == "" {
		nodeName = NoneValue
	}
	cells[3] = nodeName

	// ATTACHED
	cells[4] = v.extractAttached(obj)

	// AGE
	cells[5] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractPV extracts PersistentVolume name from source.
func (v *VolumeAttachmentExtractor) extractPV(spec map[string]any) string {
	if spec == nil {
		return NoneValue
	}

	source, ok := spec["source"].(map[string]any)
	if !ok {
		return NoneValue
	}

	// Try persistentVolumeName first
	pvName, ok := source["persistentVolumeName"].(string)
	if ok && pvName != "" {
		return pvName
	}

	// Try inlineVolumeSpec (for ephemeral volumes)
	_, ok = source["inlineVolumeSpec"].(map[string]any)
	if ok {
		return "<inline>"
	}

	return NoneValue
}

// extractAttached extracts attachment status.
func (v *VolumeAttachmentExtractor) extractAttached(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return "false"
	}

	attached, ok := status["attached"].(bool)
	if ok && attached {
		return "true"
	}

	return "false"
}

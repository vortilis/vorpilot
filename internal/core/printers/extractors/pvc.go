// pvc.go provides cell extractor for Kubernetes PersistentVolumeClaims.
//
// Columns match kubectl get pvc output:
// - NAME, STATUS, VOLUME, CAPACITY, ACCESS MODES, STORAGECLASS, VOLUMEATTRIBUTESCLASS, AGE (default)
// - VOLUMEMODE (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// PersistentVolumeClaimExtractor extracts cells from core/v1 PersistentVolumeClaim objects.
type PersistentVolumeClaimExtractor struct {
	columns []printers.ColumnDef
}

// NewPersistentVolumeClaimExtractor creates a new PersistentVolumeClaimExtractor.
func NewPersistentVolumeClaimExtractor() *PersistentVolumeClaimExtractor {
	return &PersistentVolumeClaimExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the persistent volume claim",
				Priority:    0,
			},
			{
				Name:        "STATUS",
				Type:        "string",
				Format:      "",
				Description: "Claim status (Pending, Bound, Lost)",
				Priority:    0,
			},
			{
				Name:        "VOLUME",
				Type:        "string",
				Format:      "",
				Description: "Bound volume name",
				Priority:    0,
			},
			{
				Name:        "CAPACITY",
				Type:        "string",
				Format:      "",
				Description: "Allocated capacity",
				Priority:    0,
			},
			{
				Name:        "ACCESS MODES",
				Type:        "string",
				Format:      "",
				Description: "Access modes (RWO, ROX, RWX)",
				Priority:    0,
			},
			{
				Name:        "STORAGECLASS",
				Type:        "string",
				Format:      "",
				Description: "Storage class name",
				Priority:    0,
			},
			{
				Name:        "VOLUMEATTRIBUTESCLASS",
				Type:        "string",
				Format:      "",
				Description: "Volume attributes class name",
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
				Name:        "VOLUMEMODE",
				Type:        "string",
				Format:      "",
				Description: "Volume mode (Filesystem, Block)",
				Priority:    1,
			},
		},
	}
}

// Columns returns the column definitions for PersistentVolumeClaim.
func (p *PersistentVolumeClaimExtractor) Columns() []printers.ColumnDef {
	return p.columns
}

// Extract extracts cell values from a PersistentVolumeClaim object.
func (p *PersistentVolumeClaimExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(p.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// STATUS
	phase := ExtractString(obj, "status", "phase")
	if phase == "" {
		phase = UnknownValue
	}
	cells[1] = phase

	// VOLUME
	volumeName := ExtractString(obj, "spec", "volumeName")
	if volumeName == "" {
		volumeName = NoneValue
	}
	cells[2] = volumeName

	// CAPACITY (from status, not spec)
	cells[3] = p.extractCapacity(obj)

	// ACCESS MODES (from status if bound, else from spec)
	cells[4] = p.extractAccessModes(obj)

	// STORAGECLASS
	storageClass := ExtractString(obj, "spec", "storageClassName")
	if storageClass == "" {
		storageClass = NoneValue
	}
	cells[5] = storageClass

	// VOLUMEATTRIBUTESCLASS
	volumeAttributesClass := ExtractString(obj, "spec", "volumeAttributesClassName")
	if volumeAttributesClass == "" {
		volumeAttributesClass = NoneValue
	}
	cells[6] = volumeAttributesClass

	// AGE
	cells[7] = ExtractAge(obj)

	// VOLUMEMODE (wide)
	volumeMode := ExtractString(obj, "spec", "volumeMode")
	if volumeMode == "" {
		volumeMode = "Filesystem" // Default
	}
	cells[8] = volumeMode

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractCapacity extracts allocated capacity from PVC status.
func (p *PersistentVolumeClaimExtractor) extractCapacity(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return NoneValue
	}

	capacity, ok := status["capacity"].(map[string]any)
	if !ok {
		return NoneValue
	}

	storage, ok := capacity["storage"].(string)
	if !ok {
		return NoneValue
	}

	return storage
}

// extractAccessModes extracts and formats access modes.
func (p *PersistentVolumeClaimExtractor) extractAccessModes(obj map[string]any) string {
	// Try status first (actual allocated modes)
	status, ok := obj["status"].(map[string]any)
	if ok {
		if modes := p.formatAccessModes(status); modes != NoneValue {
			return modes
		}
	}

	// Fall back to spec (requested modes)
	spec, ok := obj["spec"].(map[string]any)
	if ok {
		return p.formatAccessModes(spec)
	}

	return NoneValue
}

// formatAccessModes formats access modes from spec or status.
func (p *PersistentVolumeClaimExtractor) formatAccessModes(parent map[string]any) string {
	accessModes, ok := parent["accessModes"].([]any)
	if !ok || len(accessModes) == 0 {
		return NoneValue
	}

	var modes []string
	for _, mode := range accessModes {
		modeStr, ok := mode.(string)
		if !ok {
			continue
		}
		// Convert to abbreviated form
		switch modeStr {
		case "ReadWriteOnce":
			modes = append(modes, "RWO")
		case "ReadOnlyMany":
			modes = append(modes, "ROX")
		case "ReadWriteMany":
			modes = append(modes, "RWX")
		case "ReadWriteOncePod":
			modes = append(modes, "RWOP")
		default:
			modes = append(modes, modeStr)
		}
	}

	if len(modes) == 0 {
		return NoneValue
	}

	return strings.Join(modes, ",")
}

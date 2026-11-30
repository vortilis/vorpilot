// storageclass.go provides cell extractor for Kubernetes StorageClasses.
//
// Columns match kubectl get storageclasses output:
// - NAME, PROVISIONER, RECLAIMPOLICY, VOLUMEBINDINGMODE, ALLOWVOLUMEEXPANSION, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// StorageClassExtractor extracts cells from storage.k8s.io/v1 StorageClass objects.
type StorageClassExtractor struct {
	columns []printers.ColumnDef
}

// NewStorageClassExtractor creates a new StorageClassExtractor.
func NewStorageClassExtractor() *StorageClassExtractor {
	return &StorageClassExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the storage class",
				Priority:    0,
			},
			{
				Name:        "PROVISIONER",
				Type:        "string",
				Format:      "",
				Description: "Volume provisioner",
				Priority:    0,
			},
			{
				Name:        "RECLAIMPOLICY",
				Type:        "string",
				Format:      "",
				Description: "Reclaim policy (Delete/Retain)",
				Priority:    0,
			},
			{
				Name:        "VOLUMEBINDINGMODE",
				Type:        "string",
				Format:      "",
				Description: "Volume binding mode",
				Priority:    0,
			},
			{
				Name:        "ALLOWVOLUMEEXPANSION",
				Type:        "string",
				Format:      "",
				Description: "Whether volume expansion is allowed",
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

// Columns returns the column definitions for StorageClass.
func (s *StorageClassExtractor) Columns() []printers.ColumnDef {
	return s.columns
}

// Extract extracts cell values from a StorageClass object.
func (s *StorageClassExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(s.columns))

	// NAME (may include default marker)
	cells[0] = s.extractName(obj)

	// PROVISIONER
	provisioner, _ := obj["provisioner"].(string)
	if provisioner == "" {
		provisioner = NoneValue
	}
	cells[1] = provisioner

	// RECLAIMPOLICY
	reclaimPolicy, _ := obj["reclaimPolicy"].(string)
	if reclaimPolicy == "" {
		reclaimPolicy = "Delete" // Default
	}
	cells[2] = reclaimPolicy

	// VOLUMEBINDINGMODE
	volumeBindingMode, _ := obj["volumeBindingMode"].(string)
	if volumeBindingMode == "" {
		volumeBindingMode = "Immediate" // Default
	}
	cells[3] = volumeBindingMode

	// ALLOWVOLUMEEXPANSION
	cells[4] = s.extractAllowVolumeExpansion(obj)

	// AGE
	cells[5] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractName extracts name with default marker if applicable.
func (s *StorageClassExtractor) extractName(obj map[string]any) string {
	name := ExtractName(obj)

	// Check for default annotation
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return name
	}

	annotations, ok := metadata["annotations"].(map[string]any)
	if !ok {
		return name
	}

	// Check both possible default annotations
	if isDefault, ok := annotations["storageclass.kubernetes.io/is-default-class"].(string); ok && isDefault == "true" {
		return name + " (default)"
	}

	if isDefault, ok := annotations["storageclass.beta.kubernetes.io/is-default-class"].(string); ok && isDefault == "true" {
		return name + " (default)"
	}

	return name
}

// extractAllowVolumeExpansion extracts allow volume expansion flag.
func (s *StorageClassExtractor) extractAllowVolumeExpansion(obj map[string]any) string {
	allowExpansion, ok := obj["allowVolumeExpansion"].(bool)
	if ok && allowExpansion {
		return "true"
	}
	return "false"
}

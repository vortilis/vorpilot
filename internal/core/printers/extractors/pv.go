// pv.go provides cell extractor for Kubernetes PersistentVolumes.
//
// Columns match kubectl get pv output:
// - NAME, CAPACITY, ACCESS MODES, RECLAIM POLICY, STATUS, CLAIM, STORAGECLASS, VOLUMEATTRIBUTESCLASS, REASON, AGE (default)
// - VOLUMEMODE (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// PersistentVolumeExtractor extracts cells from core/v1 PersistentVolume objects.
type PersistentVolumeExtractor struct {
	columns []printers.ColumnDef
}

// NewPersistentVolumeExtractor creates a new PersistentVolumeExtractor.
func NewPersistentVolumeExtractor() *PersistentVolumeExtractor {
	return &PersistentVolumeExtractor{columns: []printers.ColumnDef{
		columnDef("NAME", "string", "name", "Name of the persistent volume", 0),
		columnDef("CAPACITY", "string", "", "Storage capacity", 0),
		columnDef("ACCESS MODES", "string", "", "Access modes (RWO, ROX, RWX)", 0),
		columnDef("RECLAIM POLICY", "string", "", "Reclaim policy (Retain, Delete, Recycle)", 0),
		columnDef("STATUS", "string", "", "PV status (Available, Bound, Released, Failed)", 0),
		columnDef("CLAIM", "string", "", "Bound claim (namespace/name)", 0),
		columnDef("STORAGECLASS", "string", "", "Storage class name", 0),
		columnDef("VOLUMEATTRIBUTESCLASS", "string", "", "Volume attributes class name", 0),
		columnDef("REASON", "string", "", "Reason for current status", 0),
		columnDef("AGE", "string", "date-time", "Time since creation", 0),
		columnDef("VOLUMEMODE", "string", "", "Volume mode (Filesystem, Block)", 1),
	}}
}

// Columns returns the column definitions for PersistentVolume.
func (p *PersistentVolumeExtractor) Columns() []printers.ColumnDef {
	return p.columns
}

// Extract extracts cell values from a PersistentVolume object.
func (p *PersistentVolumeExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(p.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// CAPACITY
	cells[1] = p.extractCapacity(obj)

	// ACCESS MODES
	cells[2] = p.extractAccessModes(obj)

	// RECLAIM POLICY
	reclaimPolicy := ExtractString(obj, "spec", "persistentVolumeReclaimPolicy")
	if reclaimPolicy == "" {
		reclaimPolicy = NoneValue
	}
	cells[3] = reclaimPolicy

	// STATUS
	phase := ExtractString(obj, "status", "phase")
	if phase == "" {
		phase = UnknownValue
	}
	cells[4] = phase

	// CLAIM (namespace/name)
	cells[5] = p.extractClaimRef(obj)

	// STORAGECLASS
	storageClass := ExtractString(obj, "spec", "storageClassName")
	if storageClass == "" {
		storageClass = NoneValue
	}
	cells[6] = storageClass

	// VOLUMEATTRIBUTESCLASS
	volumeAttributesClass := ExtractString(obj, "spec", "volumeAttributesClassName")
	if volumeAttributesClass == "" {
		volumeAttributesClass = NoneValue
	}
	cells[7] = volumeAttributesClass

	// REASON
	reason := ExtractString(obj, "status", "reason")
	if reason == "" {
		reason = NoneValue
	}
	cells[8] = reason

	// AGE
	cells[9] = ExtractAge(obj)

	// VOLUMEMODE (wide)
	volumeMode := ExtractString(obj, "spec", "volumeMode")
	if volumeMode == "" {
		volumeMode = "Filesystem" // Default
	}
	cells[10] = volumeMode

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractCapacity extracts storage capacity from PV spec.
func (p *PersistentVolumeExtractor) extractCapacity(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	capacity, ok := spec["capacity"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	storage, ok := capacity["storage"].(string)
	if !ok {
		return UnknownValue
	}

	return storage
}

// extractAccessModes extracts and formats access modes.
func (p *PersistentVolumeExtractor) extractAccessModes(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	accessModes, ok := spec["accessModes"].([]any)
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

// extractClaimRef extracts bound claim reference as namespace/name.
func (p *PersistentVolumeExtractor) extractClaimRef(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	claimRef, ok := spec["claimRef"].(map[string]any)
	if !ok {
		return NoneValue
	}

	namespace, _ := claimRef["namespace"].(string)
	name, _ := claimRef["name"].(string)

	if name == "" {
		return NoneValue
	}

	if namespace != "" {
		return namespace + "/" + name
	}
	return name
}

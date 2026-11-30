// csidriver.go provides cell extractor for Kubernetes CSIDrivers.
//
// Columns match kubectl get csidrivers output:
// - NAME, ATTACHREQUIRED, PODINFOONMOUNT, STORAGECAPACITY, TOKENREQUESTS, REQUIRESREPUBLISH, MODES, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// CSIDriverExtractor extracts cells from storage.k8s.io/v1 CSIDriver objects.
type CSIDriverExtractor struct {
	columns []printers.ColumnDef
}

// NewCSIDriverExtractor creates a new CSIDriverExtractor.
func NewCSIDriverExtractor() *CSIDriverExtractor {
	return &CSIDriverExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the CSI driver",
				Priority:    0,
			},
			{
				Name:        "ATTACHREQUIRED",
				Type:        "string",
				Format:      "",
				Description: "Whether attach is required",
				Priority:    0,
			},
			{
				Name:        "PODINFOONMOUNT",
				Type:        "string",
				Format:      "",
				Description: "Whether pod info is required on mount",
				Priority:    0,
			},
			{
				Name:        "STORAGECAPACITY",
				Type:        "string",
				Format:      "",
				Description: "Whether storage capacity tracking is enabled",
				Priority:    0,
			},
			{
				Name:        "TOKENREQUESTS",
				Type:        "string",
				Format:      "",
				Description: "Token requests audience",
				Priority:    0,
			},
			{
				Name:        "REQUIRESREPUBLISH",
				Type:        "string",
				Format:      "",
				Description: "Whether republish is required",
				Priority:    0,
			},
			{
				Name:        "MODES",
				Type:        "string",
				Format:      "",
				Description: "Volume lifecycle modes",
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

// Columns returns the column definitions for CSIDriver.
func (c *CSIDriverExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a CSIDriver object.
func (c *CSIDriverExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	spec, _ := obj["spec"].(map[string]any)

	// ATTACHREQUIRED
	cells[1] = c.extractBool(spec, "attachRequired", true) // default true

	// PODINFOONMOUNT
	cells[2] = c.extractBool(spec, "podInfoOnMount", false)

	// STORAGECAPACITY
	cells[3] = c.extractBool(spec, "storageCapacity", false)

	// TOKENREQUESTS
	cells[4] = c.extractTokenRequests(spec)

	// REQUIRESREPUBLISH
	cells[5] = c.extractBool(spec, "requiresRepublish", false)

	// MODES
	cells[6] = c.extractModes(spec)

	// AGE
	cells[7] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractBool extracts a boolean field with default value.
func (c *CSIDriverExtractor) extractBool(spec map[string]any, field string, defaultVal bool) string {
	if spec == nil {
		if defaultVal {
			return "true"
		}
		return "false"
	}

	val, ok := spec[field].(bool)
	if !ok {
		if defaultVal {
			return "true"
		}
		return "false"
	}

	if val {
		return "true"
	}
	return "false"
}

// extractTokenRequests extracts token request audiences.
func (c *CSIDriverExtractor) extractTokenRequests(spec map[string]any) string {
	if spec == nil {
		return NoneValue
	}

	tokenRequests, ok := spec["tokenRequests"].([]any)
	if !ok || len(tokenRequests) == 0 {
		return NoneValue
	}

	var audiences []string
	for _, tr := range tokenRequests {
		request, ok := tr.(map[string]any)
		if !ok {
			continue
		}
		audience, _ := request["audience"].(string)
		if audience != "" {
			audiences = append(audiences, audience)
		}
	}

	if len(audiences) == 0 {
		return NoneValue
	}

	return strings.Join(audiences, ",")
}

// extractModes extracts volume lifecycle modes.
func (c *CSIDriverExtractor) extractModes(spec map[string]any) string {
	if spec == nil {
		return NoneValue
	}

	modes, ok := spec["volumeLifecycleModes"].([]any)
	if !ok || len(modes) == 0 {
		return "Persistent" // Default
	}

	var modeStrs []string
	for _, m := range modes {
		if mode, ok := m.(string); ok {
			modeStrs = append(modeStrs, mode)
		}
	}

	if len(modeStrs) == 0 {
		return "Persistent"
	}

	return strings.Join(modeStrs, ",")
}

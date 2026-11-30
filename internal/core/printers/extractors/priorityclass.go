// priorityclass.go provides cell extractor for Kubernetes PriorityClasses.
//
// PriorityClass defines the priority of pods for scheduling.
// Higher priority pods are scheduled before lower priority pods.
//
// Columns match kubectl get priorityclasses output:
// - NAME, VALUE, GLOBAL-DEFAULT, AGE, PREEMPTIONPOLICY (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// PriorityClassExtractor extracts cells from scheduling.k8s.io/v1 PriorityClass objects.
type PriorityClassExtractor struct {
	columns []printers.ColumnDef
}

// NewPriorityClassExtractor creates a new PriorityClassExtractor.
func NewPriorityClassExtractor() *PriorityClassExtractor {
	return &PriorityClassExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the priority class",
				Priority:    0,
			},
			{
				Name:        "VALUE",
				Type:        "integer",
				Format:      "",
				Description: "Priority value (higher = more priority)",
				Priority:    0,
			},
			{
				Name:        "GLOBAL-DEFAULT",
				Type:        "boolean",
				Format:      "",
				Description: "Whether this is the global default",
				Priority:    0,
			},
			{
				Name:        "AGE",
				Type:        "string",
				Format:      "date-time",
				Description: "Time since creation",
				Priority:    0,
			},
			{
				Name:        "PREEMPTIONPOLICY",
				Type:        "string",
				Format:      "",
				Description: "Preemption policy (PreemptLowerPriority or Never)",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for PriorityClass.
func (p *PriorityClassExtractor) Columns() []printers.ColumnDef {
	return p.columns
}

// Extract extracts cell values from a PriorityClass object.
func (p *PriorityClassExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(p.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// VALUE
	cells[1] = p.extractValue(obj)

	// GLOBAL-DEFAULT
	cells[2] = p.extractGlobalDefault(obj)

	// AGE
	cells[3] = ExtractAge(obj)

	// PREEMPTIONPOLICY
	cells[4] = p.extractPreemptionPolicy(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractValue extracts the priority value.
func (p *PriorityClassExtractor) extractValue(obj map[string]any) string {
	value := ExtractInt64(obj, "value")
	return FormatInt64(value)
}

// extractGlobalDefault checks if this is the global default priority class.
func (p *PriorityClassExtractor) extractGlobalDefault(obj map[string]any) string {
	globalDefault, ok := obj["globalDefault"].(bool)
	if ok && globalDefault {
		return "true"
	}
	return "false"
}

// extractPreemptionPolicy extracts the preemption policy.
func (p *PriorityClassExtractor) extractPreemptionPolicy(obj map[string]any) string {
	policy, _ := obj["preemptionPolicy"].(string)
	if policy == "" {
		// Default is PreemptLowerPriority
		return "PreemptLowerPriority"
	}
	return policy
}

// prioritylevelconfiguration.go provides cell extractor for Kubernetes PriorityLevelConfigurations.
//
// PriorityLevelConfiguration is part of API Priority and Fairness (APF) for defining
// concurrency limits and queuing behavior for request handling.
//
// Columns match kubectl get prioritylevelconfigurations output:
// - NAME, TYPE, NOMINALCONCURRENCYSHARES, QUEUES, HANDSIZE, QUEUELENGTHLIMIT, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// PriorityLevelConfigurationExtractor extracts cells from flowcontrol.apiserver.k8s.io
// PriorityLevelConfiguration objects of every version registered in app/printers.go.
type PriorityLevelConfigurationExtractor struct {
	columns []printers.ColumnDef
}

// NewPriorityLevelConfigurationExtractor creates a new PriorityLevelConfigurationExtractor.
func NewPriorityLevelConfigurationExtractor() *PriorityLevelConfigurationExtractor {
	return &PriorityLevelConfigurationExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the priority level",
				Priority:    0,
			},
			{
				Name:        "TYPE",
				Type:        "string",
				Format:      "",
				Description: "Type (Limited or Exempt)",
				Priority:    0,
			},
			{
				Name:        "NOMINALCONCURRENCYSHARES",
				Type:        "integer",
				Format:      "",
				Description: "Nominal concurrency shares",
				Priority:    0,
			},
			{
				Name:        "QUEUES",
				Type:        "integer",
				Format:      "",
				Description: "Number of queues",
				Priority:    0,
			},
			{
				Name:        "HANDSIZE",
				Type:        "integer",
				Format:      "",
				Description: "Hand size for shuffle sharding",
				Priority:    0,
			},
			{
				Name:        "QUEUELENGTHLIMIT",
				Type:        "integer",
				Format:      "",
				Description: "Max requests per queue",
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

// Columns returns the column definitions for PriorityLevelConfiguration.
func (p *PriorityLevelConfigurationExtractor) Columns() []printers.ColumnDef {
	return p.columns
}

// Extract extracts cell values from a PriorityLevelConfiguration object.
func (p *PriorityLevelConfigurationExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(p.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// TYPE
	cells[1] = p.extractType(obj)

	// Get limited configuration for remaining fields
	limited := p.getLimitedConfig(obj)

	// NOMINALCONCURRENCYSHARES
	cells[2] = p.extractNominalConcurrencyShares(limited)

	// QUEUES
	cells[3] = p.extractQueues(limited)

	// HANDSIZE
	cells[4] = p.extractHandSize(limited)

	// QUEUELENGTHLIMIT
	cells[5] = p.extractQueueLengthLimit(limited)

	// AGE
	cells[6] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractType extracts the priority level type (Limited or Exempt).
func (p *PriorityLevelConfigurationExtractor) extractType(obj map[string]any) string {
	plType := ExtractString(obj, "spec", "type")
	if plType == "" {
		return NoneValue
	}
	return plType
}

// getLimitedConfig returns the limited configuration if present.
func (p *PriorityLevelConfigurationExtractor) getLimitedConfig(obj map[string]any) map[string]any {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return nil
	}

	limited, ok := spec["limited"].(map[string]any)
	if !ok {
		return nil
	}
	return limited
}

// extractNominalConcurrencyShares extracts the nominal concurrency shares.
func (p *PriorityLevelConfigurationExtractor) extractNominalConcurrencyShares(limited map[string]any) string {
	if limited == nil {
		return NoneValue
	}

	// Try nominalConcurrencyShares first (K8s 1.29+)
	if shares, ok := numberValue(limited["nominalConcurrencyShares"]); ok {
		return FormatInt64(shares)
	}

	// Fallback to assuredConcurrencyShares (deprecated)
	if shares, ok := numberValue(limited["assuredConcurrencyShares"]); ok {
		return FormatInt64(shares)
	}

	return NoneValue
}

// extractQueues extracts the number of queues.
func (p *PriorityLevelConfigurationExtractor) extractQueues(limited map[string]any) string {
	if limited == nil {
		return NoneValue
	}

	qc, ok := limited["limitResponse"].(map[string]any)
	if !ok {
		return NoneValue
	}

	queuing, ok := qc["queuing"].(map[string]any)
	if !ok {
		return NoneValue
	}

	if queues, ok := numberValue(queuing["queues"]); ok {
		return FormatInt64(queues)
	}
	return NoneValue
}

// extractHandSize extracts the hand size for shuffle sharding.
func (p *PriorityLevelConfigurationExtractor) extractHandSize(limited map[string]any) string {
	if limited == nil {
		return NoneValue
	}

	qc, ok := limited["limitResponse"].(map[string]any)
	if !ok {
		return NoneValue
	}

	queuing, ok := qc["queuing"].(map[string]any)
	if !ok {
		return NoneValue
	}

	if handSize, ok := numberValue(queuing["handSize"]); ok {
		return FormatInt64(handSize)
	}
	return NoneValue
}

// extractQueueLengthLimit extracts the queue length limit.
func (p *PriorityLevelConfigurationExtractor) extractQueueLengthLimit(limited map[string]any) string {
	if limited == nil {
		return NoneValue
	}

	qc, ok := limited["limitResponse"].(map[string]any)
	if !ok {
		return NoneValue
	}

	queuing, ok := qc["queuing"].(map[string]any)
	if !ok {
		return NoneValue
	}

	if limit, ok := numberValue(queuing["queueLengthLimit"]); ok {
		return FormatInt64(limit)
	}
	return NoneValue
}

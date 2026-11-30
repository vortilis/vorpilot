// mutatingwebhook.go provides cell extractor for Kubernetes MutatingWebhookConfigurations.
//
// Columns match kubectl get mutatingwebhookconfigurations output:
// - NAME, WEBHOOKS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// MutatingWebhookConfigurationExtractor extracts cells from admissionregistration.k8s.io/v1
// MutatingWebhookConfiguration objects.
type MutatingWebhookConfigurationExtractor struct {
	columns []printers.ColumnDef
}

// NewMutatingWebhookConfigurationExtractor creates a new MutatingWebhookConfigurationExtractor.
func NewMutatingWebhookConfigurationExtractor() *MutatingWebhookConfigurationExtractor {
	return &MutatingWebhookConfigurationExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the mutating webhook configuration",
				Priority:    0,
			},
			{
				Name:        "WEBHOOKS",
				Type:        "integer",
				Format:      "",
				Description: "Number of webhooks",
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

// Columns returns the column definitions for MutatingWebhookConfiguration.
func (m *MutatingWebhookConfigurationExtractor) Columns() []printers.ColumnDef {
	return m.columns
}

// Extract extracts cell values from a MutatingWebhookConfiguration object.
func (m *MutatingWebhookConfigurationExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(m.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// WEBHOOKS count
	webhooks, ok := obj["webhooks"].([]any)
	if ok {
		cells[1] = FormatInt64(int64(len(webhooks)))
	} else {
		cells[1] = "0"
	}

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

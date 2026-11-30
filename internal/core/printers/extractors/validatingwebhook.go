// validatingwebhook.go provides cell extractor for Kubernetes ValidatingWebhookConfigurations.
//
// Columns match kubectl get validatingwebhookconfigurations output:
// - NAME, WEBHOOKS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ValidatingWebhookConfigurationExtractor extracts cells from admissionregistration.k8s.io/v1
// ValidatingWebhookConfiguration objects.
type ValidatingWebhookConfigurationExtractor struct {
	columns []printers.ColumnDef
}

// NewValidatingWebhookConfigurationExtractor creates a new ValidatingWebhookConfigurationExtractor.
func NewValidatingWebhookConfigurationExtractor() *ValidatingWebhookConfigurationExtractor {
	return &ValidatingWebhookConfigurationExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the validating webhook configuration",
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

// Columns returns the column definitions for ValidatingWebhookConfiguration.
func (v *ValidatingWebhookConfigurationExtractor) Columns() []printers.ColumnDef {
	return v.columns
}

// Extract extracts cell values from a ValidatingWebhookConfiguration object.
func (v *ValidatingWebhookConfigurationExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(v.columns))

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

// serviceaccount.go provides cell extractor for Kubernetes ServiceAccounts.
//
// Columns match kubectl get serviceaccounts output:
// - NAME, SECRETS, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"

	"vortilis.com/vorpilot/internal/core/printers"
)

// ServiceAccountExtractor extracts cells from core/v1 ServiceAccount objects.
type ServiceAccountExtractor struct {
	columns []printers.ColumnDef
}

// NewServiceAccountExtractor creates a new ServiceAccountExtractor.
func NewServiceAccountExtractor() *ServiceAccountExtractor {
	return &ServiceAccountExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the service account",
				Priority:    0,
			},
			{
				Name:        "SECRETS",
				Type:        "integer",
				Format:      "",
				Description: "Number of secrets",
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

// Columns returns the column definitions for ServiceAccount.
func (s *ServiceAccountExtractor) Columns() []printers.ColumnDef {
	return s.columns
}

// Extract extracts cell values from a ServiceAccount object.
func (s *ServiceAccountExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(s.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// SECRETS count
	secretsCount := 0
	if secrets, ok := obj["secrets"].([]any); ok {
		secretsCount = len(secrets)
	}
	cells[1] = fmt.Sprintf("%d", secretsCount)

	// AGE
	cells[2] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// secret.go provides cell extractor for Kubernetes Secrets.
//
// Columns match kubectl get secrets output:
// - NAME, TYPE, DATA, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"

	"vortilis.com/vorpilot/internal/core/printers"
)

// SecretExtractor extracts cells from core/v1 Secret objects.
type SecretExtractor struct {
	columns []printers.ColumnDef
}

// NewSecretExtractor creates a new SecretExtractor.
func NewSecretExtractor() *SecretExtractor {
	return &SecretExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the secret",
				Priority:    0,
			},
			{
				Name:        "TYPE",
				Type:        "string",
				Format:      "",
				Description: "Secret type",
				Priority:    0,
			},
			{
				Name:        "DATA",
				Type:        "integer",
				Format:      "",
				Description: "Number of data entries",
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

// Columns returns the column definitions for Secret.
func (s *SecretExtractor) Columns() []printers.ColumnDef {
	return s.columns
}

// Extract extracts cell values from a Secret object.
func (s *SecretExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(s.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// TYPE
	secretType, _ := obj["type"].(string)
	if secretType == "" {
		secretType = "Opaque"
	}
	cells[1] = secretType

	// DATA (count)
	dataCount := 0
	if data, ok := obj["data"].(map[string]any); ok {
		dataCount = len(data)
	}
	cells[2] = fmt.Sprintf("%d", dataCount)

	// AGE
	cells[3] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

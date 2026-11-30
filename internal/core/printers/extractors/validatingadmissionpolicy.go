// validatingadmissionpolicy.go provides cell extractor for Kubernetes ValidatingAdmissionPolicies.
//
// ValidatingAdmissionPolicy: alpha 1.26, beta 1.28, GA 1.30.
//
// Columns match kubectl get validatingadmissionpolicies output:
// - NAME, VALIDATIONS, PARAMKIND, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ValidatingAdmissionPolicyExtractor extracts cells from admissionregistration.k8s.io
// ValidatingAdmissionPolicy objects of every version registered in app/printers.go.
type ValidatingAdmissionPolicyExtractor struct {
	columns []printers.ColumnDef
}

// NewValidatingAdmissionPolicyExtractor creates a new ValidatingAdmissionPolicyExtractor.
func NewValidatingAdmissionPolicyExtractor() *ValidatingAdmissionPolicyExtractor {
	return &ValidatingAdmissionPolicyExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the validating admission policy",
				Priority:    0,
			},
			{
				Name:        "VALIDATIONS",
				Type:        "integer",
				Format:      "",
				Description: "Number of validation rules",
				Priority:    0,
			},
			{
				Name:        "PARAMKIND",
				Type:        "string",
				Format:      "",
				Description: "Parameter kind reference",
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

// Columns returns the column definitions for ValidatingAdmissionPolicy.
func (v *ValidatingAdmissionPolicyExtractor) Columns() []printers.ColumnDef {
	return v.columns
}

// Extract extracts cell values from a ValidatingAdmissionPolicy object.
func (v *ValidatingAdmissionPolicyExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(v.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// VALIDATIONS count
	cells[1] = v.extractValidationsCount(obj)

	// PARAMKIND
	cells[2] = v.extractParamKind(obj)

	// AGE
	cells[3] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractValidationsCount counts validation rules.
func (v *ValidatingAdmissionPolicyExtractor) extractValidationsCount(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "0"
	}

	validations, ok := spec["validations"].([]any)
	if !ok {
		return "0"
	}

	return FormatInt64(int64(len(validations)))
}

// extractParamKind extracts parameter kind as "apiVersion/Kind".
func (v *ValidatingAdmissionPolicyExtractor) extractParamKind(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	paramKind, ok := spec["paramKind"].(map[string]any)
	if !ok {
		return NoneValue
	}

	apiVersion, _ := paramKind["apiVersion"].(string)
	kind, _ := paramKind["kind"].(string)

	if apiVersion == "" && kind == "" {
		return NoneValue
	}

	if apiVersion != "" && kind != "" {
		return apiVersion + "/" + kind
	}

	if kind != "" {
		return kind
	}

	return apiVersion
}

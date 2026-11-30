// mutatingadmissionpolicy.go provides cell extractor for Kubernetes MutatingAdmissionPolicies.
//
// MutatingAdmissionPolicy: alpha 1.32, beta 1.34, GA 1.36.
//
// Columns match kubectl get mutatingadmissionpolicies output:
// - NAME, MUTATIONS, PARAMKIND, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// MutatingAdmissionPolicyExtractor extracts cells from admissionregistration.k8s.io
// MutatingAdmissionPolicy objects of every version registered in app/printers.go.
type MutatingAdmissionPolicyExtractor struct {
	columns []printers.ColumnDef
}

// NewMutatingAdmissionPolicyExtractor creates a new MutatingAdmissionPolicyExtractor.
func NewMutatingAdmissionPolicyExtractor() *MutatingAdmissionPolicyExtractor {
	return &MutatingAdmissionPolicyExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the mutating admission policy",
				Priority:    0,
			},
			{
				Name:        "MUTATIONS",
				Type:        "integer",
				Format:      "",
				Description: "Number of mutation rules",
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

// Columns returns the column definitions for MutatingAdmissionPolicy.
func (m *MutatingAdmissionPolicyExtractor) Columns() []printers.ColumnDef {
	return m.columns
}

// Extract extracts cell values from a MutatingAdmissionPolicy object.
func (m *MutatingAdmissionPolicyExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(m.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// MUTATIONS count
	cells[1] = m.extractMutationsCount(obj)

	// PARAMKIND
	cells[2] = m.extractParamKind(obj)

	// AGE
	cells[3] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractMutationsCount counts mutation rules.
func (m *MutatingAdmissionPolicyExtractor) extractMutationsCount(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return "0"
	}

	mutations, ok := spec["mutations"].([]any)
	if !ok {
		return "0"
	}

	return FormatInt64(int64(len(mutations)))
}

// extractParamKind extracts parameter kind as "apiVersion/Kind".
func (m *MutatingAdmissionPolicyExtractor) extractParamKind(obj map[string]any) string {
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

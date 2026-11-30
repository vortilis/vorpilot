// leasecandidate.go provides cell extractor for Kubernetes LeaseCandidates.
//
// LeaseCandidate (alpha 1.31, beta 1.33) serves coordinated leader election.
// It allows components to announce candidacy for leader election with version info.
//
// Columns match kubectl get leasecandidates output:
// - NAME, LEASENAME, BINARYVERSION, EMULATIONVERSION, AGE (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// LeaseCandidateExtractor extracts cells from coordination.k8s.io
// LeaseCandidate objects of every version registered in app/printers.go.
type LeaseCandidateExtractor struct {
	columns []printers.ColumnDef
}

// NewLeaseCandidateExtractor creates a new LeaseCandidateExtractor.
func NewLeaseCandidateExtractor() *LeaseCandidateExtractor {
	return &LeaseCandidateExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the lease candidate",
				Priority:    0,
			},
			{
				Name:        "LEASENAME",
				Type:        "string",
				Format:      "",
				Description: "Name of the lease being contested",
				Priority:    0,
			},
			{
				Name:        "BINARYVERSION",
				Type:        "string",
				Format:      "",
				Description: "Binary version of the candidate",
				Priority:    0,
			},
			{
				Name:        "EMULATIONVERSION",
				Type:        "string",
				Format:      "",
				Description: "Emulation version for compatibility",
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

// Columns returns the column definitions for LeaseCandidate.
func (l *LeaseCandidateExtractor) Columns() []printers.ColumnDef {
	return l.columns
}

// Extract extracts cell values from a LeaseCandidate object.
func (l *LeaseCandidateExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(l.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// LEASENAME
	cells[1] = l.extractLeaseName(obj)

	// BINARYVERSION
	cells[2] = l.extractBinaryVersion(obj)

	// EMULATIONVERSION
	cells[3] = l.extractEmulationVersion(obj)

	// AGE
	cells[4] = ExtractAge(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractLeaseName extracts the lease name from spec.
func (l *LeaseCandidateExtractor) extractLeaseName(obj map[string]any) string {
	leaseName := ExtractString(obj, "spec", "leaseName")
	if leaseName == "" {
		return NoneValue
	}
	return leaseName
}

// extractBinaryVersion extracts the binary version from spec.
func (l *LeaseCandidateExtractor) extractBinaryVersion(obj map[string]any) string {
	version := ExtractString(obj, "spec", "binaryVersion")
	if version == "" {
		return NoneValue
	}
	return version
}

// extractEmulationVersion extracts the emulation version from spec.
func (l *LeaseCandidateExtractor) extractEmulationVersion(obj map[string]any) string {
	version := ExtractString(obj, "spec", "emulationVersion")
	if version == "" {
		return NoneValue
	}
	return version
}

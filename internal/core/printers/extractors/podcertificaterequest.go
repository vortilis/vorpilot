// podcertificaterequest.go provides cell extractor for Kubernetes PodCertificateRequests.
//
// PodCertificateRequest (alpha 1.34, beta 1.35, GA 1.37) requests certificates
// on behalf of pods. Similar to CSR but pod-scoped with automatic verification.
//
// Columns match kubectl get podcertificaterequests output:
// - NAME, PODNAME, SERVICEACCOUNTNAME, NODENAME, SIGNERNAME, STATE, UNVERIFIEDUSERANNOTATIONS (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// PodCertificateRequestExtractor extracts cells from certificates.k8s.io
// PodCertificateRequest objects of every version registered in app/printers.go.
type PodCertificateRequestExtractor struct {
	columns []printers.ColumnDef
}

// NewPodCertificateRequestExtractor creates a new PodCertificateRequestExtractor.
func NewPodCertificateRequestExtractor() *PodCertificateRequestExtractor {
	return &PodCertificateRequestExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the pod certificate request",
				Priority:    0,
			},
			{
				Name:        "PODNAME",
				Type:        "string",
				Format:      "",
				Description: "Name of the pod requesting certificate",
				Priority:    0,
			},
			{
				Name:        "SERVICEACCOUNTNAME",
				Type:        "string",
				Format:      "",
				Description: "Service account of the requesting pod",
				Priority:    0,
			},
			{
				Name:        "NODENAME",
				Type:        "string",
				Format:      "",
				Description: "Node where the requesting pod runs",
				Priority:    0,
			},
			{
				Name:        "SIGNERNAME",
				Type:        "string",
				Format:      "",
				Description: "Name of the signer",
				Priority:    0,
			},
			{
				Name:        "STATE",
				Type:        "string",
				Format:      "",
				Description: "Current state (Pending/Issued/Denied/Failed)",
				Priority:    0,
			},
			{
				Name:        "UNVERIFIEDUSERANNOTATIONS",
				Type:        "string",
				Format:      "",
				Description: "User-provided annotations (unverified)",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for PodCertificateRequest.
func (p *PodCertificateRequestExtractor) Columns() []printers.ColumnDef {
	return p.columns
}

// Extract extracts cell values from a PodCertificateRequest object.
func (p *PodCertificateRequestExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(p.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// PODNAME
	cells[1] = p.extractPodName(obj)

	// SERVICEACCOUNTNAME
	cells[2] = p.extractServiceAccountName(obj)

	// NODENAME
	cells[3] = p.extractNodeName(obj)

	// SIGNERNAME
	cells[4] = p.extractSignerName(obj)

	// STATE
	cells[5] = p.extractState(obj)

	// UNVERIFIEDUSERANNOTATIONS
	cells[6] = p.extractUnverifiedUserAnnotations(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractPodName extracts the pod name from spec.
func (p *PodCertificateRequestExtractor) extractPodName(obj map[string]any) string {
	podName := ExtractString(obj, "spec", "podName")
	if podName == "" {
		return NoneValue
	}
	return podName
}

// extractServiceAccountName extracts the service account name from spec.
func (p *PodCertificateRequestExtractor) extractServiceAccountName(obj map[string]any) string {
	saName := ExtractString(obj, "spec", "serviceAccountName")
	if saName == "" {
		return NoneValue
	}
	return saName
}

// extractNodeName extracts the node name from spec.
func (p *PodCertificateRequestExtractor) extractNodeName(obj map[string]any) string {
	nodeName := ExtractString(obj, "spec", "nodeName")
	if nodeName == "" {
		return NoneValue
	}
	return nodeName
}

// extractSignerName extracts the signer name from spec.
func (p *PodCertificateRequestExtractor) extractSignerName(obj map[string]any) string {
	signerName := ExtractString(obj, "spec", "signerName")
	if signerName == "" {
		return NoneValue
	}
	return signerName
}

// extractState extracts the current state from status.
func (p *PodCertificateRequestExtractor) extractState(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return "Pending"
	}

	// Check conditions for state
	conditions, ok := status["conditions"].([]any)
	if !ok || len(conditions) == 0 {
		return "Pending"
	}

	// Look for the most relevant condition
	for _, cond := range conditions {
		condition, ok := cond.(map[string]any)
		if !ok {
			continue
		}

		condType, _ := condition["type"].(string)
		condStatus, _ := condition["status"].(string)

		if condStatus != "True" {
			continue
		}

		switch condType {
		case "Issued":
			return "Issued"
		case "Denied":
			return "Denied"
		case "Failed":
			return "Failed"
		}
	}

	return "Pending"
}

// extractUnverifiedUserAnnotations extracts user-provided annotations.
func (p *PodCertificateRequestExtractor) extractUnverifiedUserAnnotations(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	annotations, ok := spec["unverifiedUserAnnotations"].(map[string]any)
	if !ok || len(annotations) == 0 {
		return NoneValue
	}

	// Format as "key1=value1,key2=value2" (sorted)
	keys := make([]string, 0, len(annotations))
	for k := range annotations {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(annotations))
	for _, k := range keys {
		v, _ := annotations[k].(string)
		parts = append(parts, k+"="+v)
	}

	return strings.Join(parts, ",")
}

// csr.go provides cell extractor for Kubernetes CertificateSigningRequests.
//
// CertificateSigningRequest (CSR) is used to request certificate signing by the cluster CA.
//
// Columns match kubectl get csr output:
// - NAME, AGE, SIGNERNAME, REQUESTOR, REQUESTEDDURATION, CONDITION (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"strings"
	"time"

	"vortilis.com/vorpilot/internal/core/printers"
)

// CertificateSigningRequestExtractor extracts cells from certificates.k8s.io/v1
// CertificateSigningRequest objects.
type CertificateSigningRequestExtractor struct {
	columns []printers.ColumnDef
}

// NewCertificateSigningRequestExtractor creates a new CertificateSigningRequestExtractor.
func NewCertificateSigningRequestExtractor() *CertificateSigningRequestExtractor {
	return &CertificateSigningRequestExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the CSR",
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
				Name:        "SIGNERNAME",
				Type:        "string",
				Format:      "",
				Description: "Name of the signer",
				Priority:    0,
			},
			{
				Name:        "REQUESTOR",
				Type:        "string",
				Format:      "",
				Description: "User who created the request",
				Priority:    0,
			},
			{
				Name:        "REQUESTEDDURATION",
				Type:        "string",
				Format:      "",
				Description: "Requested certificate duration",
				Priority:    0,
			},
			{
				Name:        "CONDITION",
				Type:        "string",
				Format:      "",
				Description: "Current status condition",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for CertificateSigningRequest.
func (c *CertificateSigningRequestExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a CertificateSigningRequest object.
func (c *CertificateSigningRequestExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// AGE
	cells[1] = ExtractAge(obj)

	// SIGNERNAME
	cells[2] = c.extractSignerName(obj)

	// REQUESTOR
	cells[3] = c.extractRequestor(obj)

	// REQUESTEDDURATION
	cells[4] = c.extractRequestedDuration(obj)

	// CONDITION
	cells[5] = c.extractCondition(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractSignerName extracts the signer name from spec.
func (c *CertificateSigningRequestExtractor) extractSignerName(obj map[string]any) string {
	signerName := ExtractString(obj, "spec", "signerName")
	if signerName == "" {
		return NoneValue
	}
	return signerName
}

// extractRequestor extracts the requestor from spec.
func (c *CertificateSigningRequestExtractor) extractRequestor(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	// Username is the primary requestor identifier
	username, _ := spec["username"].(string)
	if username != "" {
		return username
	}

	return NoneValue
}

// extractRequestedDuration extracts the requested certificate duration.
func (c *CertificateSigningRequestExtractor) extractRequestedDuration(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	// expirationSeconds is an int64
	expSeconds, ok := numberValue(spec["expirationSeconds"])
	if !ok {
		return NoneValue
	}

	// Convert seconds to duration string
	d := time.Duration(expSeconds) * time.Second
	return formatDurationShort(d)
}

// extractCondition extracts the current condition status.
func (c *CertificateSigningRequestExtractor) extractCondition(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return "Pending"
	}

	conditions, ok := status["conditions"].([]any)
	if !ok || len(conditions) == 0 {
		return "Pending"
	}

	// CSR conditions: Approved, Denied, Failed
	// Return the most recent relevant condition
	var approved, denied, failed bool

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
		case "Approved":
			approved = true
		case "Denied":
			denied = true
		case "Failed":
			failed = true
		}
	}

	// Priority: Failed > Denied > Approved > Pending
	var statuses []string
	if approved {
		statuses = append(statuses, "Approved")
	}
	if denied {
		statuses = append(statuses, "Denied")
	}
	if failed {
		statuses = append(statuses, "Failed")
	}

	if len(statuses) == 0 {
		return "Pending"
	}

	return strings.Join(statuses, ",")
}

// formatDurationShort formats duration in a compact form like "24h", "7d", "1y".
func formatDurationShort(d time.Duration) string {
	if d < time.Minute {
		return d.Round(time.Second).String()
	}
	if d < time.Hour {
		return d.Round(time.Minute).String()
	}
	if d < 24*time.Hour {
		return d.Round(time.Hour).String()
	}
	if d < 365*24*time.Hour {
		days := int(d.Hours() / 24)
		return FormatInt64(int64(days)) + "d"
	}
	years := int(d.Hours() / (24 * 365))
	return FormatInt64(int64(years)) + "y"
}

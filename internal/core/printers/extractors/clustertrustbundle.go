// clustertrustbundle.go provides cell extractor for Kubernetes ClusterTrustBundles.
//
// ClusterTrustBundle (alpha 1.27, beta 1.33, GA 1.37) distributes trust
// anchors (CA certificates) across the cluster.
//
// Columns match kubectl get clustertrustbundles output:
// - NAME, SIGNERNAME (default)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"vortilis.com/vorpilot/internal/core/printers"
)

// ClusterTrustBundleExtractor extracts cells from certificates.k8s.io
// ClusterTrustBundle objects of every version registered in app/printers.go.
type ClusterTrustBundleExtractor struct {
	columns []printers.ColumnDef
}

// NewClusterTrustBundleExtractor creates a new ClusterTrustBundleExtractor.
func NewClusterTrustBundleExtractor() *ClusterTrustBundleExtractor {
	return &ClusterTrustBundleExtractor{
		columns: []printers.ColumnDef{
			{
				Name:        "NAME",
				Type:        "string",
				Format:      "name",
				Description: "Name of the trust bundle",
				Priority:    0,
			},
			{
				Name:        "SIGNERNAME",
				Type:        "string",
				Format:      "",
				Description: "Name of the signer this bundle is for",
				Priority:    0,
			},
		},
	}
}

// Columns returns the column definitions for ClusterTrustBundle.
func (c *ClusterTrustBundleExtractor) Columns() []printers.ColumnDef {
	return c.columns
}

// Extract extracts cell values from a ClusterTrustBundle object.
func (c *ClusterTrustBundleExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(c.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// SIGNERNAME
	cells[1] = c.extractSignerName(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    BuildStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// extractSignerName extracts the signer name from spec.
func (c *ClusterTrustBundleExtractor) extractSignerName(obj map[string]any) string {
	signerName := ExtractString(obj, "spec", "signerName")
	if signerName == "" {
		return NoneValue
	}
	return signerName
}

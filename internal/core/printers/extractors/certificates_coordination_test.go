// certificates_coordination_test.go contains tests for certificates and coordination extractors:
// CertificateSigningRequest, ClusterTrustBundle, PodCertificateRequest, Lease, LeaseCandidate
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// CertificateSigningRequest Tests

func TestNewCertificateSigningRequestExtractor(t *testing.T) {
	e := NewCertificateSigningRequestExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 6)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "AGE", columns[1].Name)
	assert.Equal(t, "SIGNERNAME", columns[2].Name)
	assert.Equal(t, "REQUESTOR", columns[3].Name)
	assert.Equal(t, "REQUESTEDDURATION", columns[4].Name)
	assert.Equal(t, "CONDITION", columns[5].Name)
}

func TestCertificateSigningRequestExtractor_Extract(t *testing.T) {
	e := NewCertificateSigningRequestExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-csr",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"signerName":        "kubernetes.io/kube-apiserver-client",
			"username":          "system:admin",
			"expirationSeconds": float64(86400), // 24 hours
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Approved",
					"status": "True",
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 6)

	assert.Equal(t, "my-csr", result.Cells[0])
	assert.NotEmpty(t, result.Cells[1]) // AGE
	assert.Equal(t, "kubernetes.io/kube-apiserver-client", result.Cells[2])
	assert.Equal(t, "system:admin", result.Cells[3])
	assert.Equal(t, "1d", result.Cells[4]) // 24h = 1 day
	assert.Equal(t, "Approved", result.Cells[5])
}

func TestCertificateSigningRequestExtractor_Extract_Pending(t *testing.T) {
	e := NewCertificateSigningRequestExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pending-csr",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"signerName": "kubernetes.io/kubelet-serving",
			"username":   "system:node:worker-1",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "pending-csr", result.Cells[0])
	assert.Equal(t, "<none>", result.Cells[4]) // No expiration
	assert.Equal(t, "Pending", result.Cells[5])
}

func TestCertificateSigningRequestExtractor_Extract_Denied(t *testing.T) {
	e := NewCertificateSigningRequestExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "denied-csr",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"signerName": "kubernetes.io/kube-apiserver-client",
			"username":   "bad-user",
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Denied",
					"status": "True",
					"reason": "PolicyViolation",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Denied", result.Cells[5])
}

func TestCertificateSigningRequestExtractor_Extract_MultipleConditions(t *testing.T) {
	e := NewCertificateSigningRequestExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "complex-csr",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"signerName": "kubernetes.io/kube-apiserver-client",
			"username":   "user",
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Approved",
					"status": "True",
				},
				map[string]any{
					"type":   "Failed",
					"status": "True",
				},
			},
		},
	}

	result := e.Extract(obj)

	// Both Approved and Failed
	assert.Equal(t, "Approved,Failed", result.Cells[5])
}

// ClusterTrustBundle Tests

func TestNewClusterTrustBundleExtractor(t *testing.T) {
	e := NewClusterTrustBundleExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 2)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "SIGNERNAME", columns[1].Name)
}

func TestClusterTrustBundleExtractor_Extract(t *testing.T) {
	e := NewClusterTrustBundleExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name": "example.com:my-signer:abc123",
		},
		"spec": map[string]any{
			"signerName":  "example.com/my-signer",
			"trustBundle": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 2)

	assert.Equal(t, "example.com:my-signer:abc123", result.Cells[0])
	assert.Equal(t, "example.com/my-signer", result.Cells[1])
}

func TestClusterTrustBundleExtractor_Extract_NoSignerName(t *testing.T) {
	e := NewClusterTrustBundleExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name": "root-ca-bundle",
		},
		"spec": map[string]any{
			"trustBundle": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "root-ca-bundle", result.Cells[0])
	assert.Equal(t, "<none>", result.Cells[1])
}

// PodCertificateRequest Tests

func TestNewPodCertificateRequestExtractor(t *testing.T) {
	e := NewPodCertificateRequestExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 7)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "PODNAME", columns[1].Name)
	assert.Equal(t, "SERVICEACCOUNTNAME", columns[2].Name)
	assert.Equal(t, "NODENAME", columns[3].Name)
	assert.Equal(t, "SIGNERNAME", columns[4].Name)
	assert.Equal(t, "STATE", columns[5].Name)
	assert.Equal(t, "UNVERIFIEDUSERANNOTATIONS", columns[6].Name)
}

func TestPodCertificateRequestExtractor_Extract(t *testing.T) {
	e := NewPodCertificateRequestExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":      "my-pod-cert-req",
			"namespace": "default",
		},
		"spec": map[string]any{
			"podName":            "my-pod",
			"serviceAccountName": "my-sa",
			"nodeName":           "worker-1",
			"signerName":         "example.com/my-signer",
			"unverifiedUserAnnotations": map[string]any{
				"app": "myapp",
				"env": "prod",
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Issued",
					"status": "True",
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 7)

	assert.Equal(t, "my-pod-cert-req", result.Cells[0])
	assert.Equal(t, "my-pod", result.Cells[1])
	assert.Equal(t, "my-sa", result.Cells[2])
	assert.Equal(t, "worker-1", result.Cells[3])
	assert.Equal(t, "example.com/my-signer", result.Cells[4])
	assert.Equal(t, "Issued", result.Cells[5])
	assert.Equal(t, "app=myapp,env=prod", result.Cells[6])
}

func TestPodCertificateRequestExtractor_Extract_Pending(t *testing.T) {
	e := NewPodCertificateRequestExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name": "pending-req",
		},
		"spec": map[string]any{
			"podName":            "my-pod",
			"serviceAccountName": "default",
			"nodeName":           "node-1",
			"signerName":         "kubernetes.io/kube-apiserver-client",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Pending", result.Cells[5])
	assert.Equal(t, "<none>", result.Cells[6])
}

func TestPodCertificateRequestExtractor_Extract_Denied(t *testing.T) {
	e := NewPodCertificateRequestExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name": "denied-req",
		},
		"spec": map[string]any{
			"podName":    "pod",
			"signerName": "signer",
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Denied",
					"status": "True",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Denied", result.Cells[5])
}

// Lease Tests

func TestNewLeaseExtractor(t *testing.T) {
	e := NewLeaseExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "HOLDER", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestLeaseExtractor_Extract(t *testing.T) {
	e := NewLeaseExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "kube-scheduler",
			"namespace":         "kube-system",
			"creationTimestamp": time.Now().Add(-1 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"holderIdentity":       "kube-scheduler-master-1",
			"leaseDurationSeconds": float64(15),
			"acquireTime":          time.Now().Format(time.RFC3339Nano),
			"renewTime":            time.Now().Format(time.RFC3339Nano),
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "kube-scheduler", result.Cells[0])
	assert.Equal(t, "kube-scheduler-master-1", result.Cells[1])
	assert.NotEmpty(t, result.Cells[2]) // AGE
}

func TestLeaseExtractor_Extract_NodeLease(t *testing.T) {
	e := NewLeaseExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "worker-node-1",
			"namespace":         "kube-node-lease",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"holderIdentity":       "worker-node-1",
			"leaseDurationSeconds": float64(40),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "worker-node-1", result.Cells[0])
	assert.Equal(t, "worker-node-1", result.Cells[1])
}

func TestLeaseExtractor_Extract_NoHolder(t *testing.T) {
	e := NewLeaseExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty-lease",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{},
	}

	result := e.Extract(obj)

	assert.Equal(t, "empty-lease", result.Cells[0])
	assert.Equal(t, "<none>", result.Cells[1])
}

// LeaseCandidate Tests

func TestNewLeaseCandidateExtractor(t *testing.T) {
	e := NewLeaseCandidateExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 5)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "LEASENAME", columns[1].Name)
	assert.Equal(t, "BINARYVERSION", columns[2].Name)
	assert.Equal(t, "EMULATIONVERSION", columns[3].Name)
	assert.Equal(t, "AGE", columns[4].Name)
}

func TestLeaseCandidateExtractor_Extract(t *testing.T) {
	e := NewLeaseCandidateExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "kube-controller-manager-candidate-1",
			"namespace":         "kube-system",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"leaseName":        "kube-controller-manager",
			"binaryVersion":    "v1.31.0",
			"emulationVersion": "v1.30.0",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 5)

	assert.Equal(t, "kube-controller-manager-candidate-1", result.Cells[0])
	assert.Equal(t, "kube-controller-manager", result.Cells[1])
	assert.Equal(t, "v1.31.0", result.Cells[2])
	assert.Equal(t, "v1.30.0", result.Cells[3])
	assert.NotEmpty(t, result.Cells[4]) // AGE
}

func TestLeaseCandidateExtractor_Extract_NoEmulation(t *testing.T) {
	e := NewLeaseCandidateExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "scheduler-candidate",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"leaseName":     "kube-scheduler",
			"binaryVersion": "v1.31.0",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "scheduler-candidate", result.Cells[0])
	assert.Equal(t, "kube-scheduler", result.Cells[1])
	assert.Equal(t, "v1.31.0", result.Cells[2])
	assert.Equal(t, "<none>", result.Cells[3])
}

func TestLeaseCandidateExtractor_Extract_Minimal(t *testing.T) {
	e := NewLeaseCandidateExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "minimal-candidate",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{},
	}

	result := e.Extract(obj)

	assert.Equal(t, "minimal-candidate", result.Cells[0])
	assert.Equal(t, "<none>", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[2])
	assert.Equal(t, "<none>", result.Cells[3])
}

// core_v1_test.go contains tests for simple core/v1 extractors:
// Namespace, ConfigMap, Secret, PersistentVolume, PersistentVolumeClaim
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Namespace Tests

func TestNewNamespaceExtractor(t *testing.T) {
	e := NewNamespaceExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "STATUS", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestNamespaceExtractor_Extract_Active(t *testing.T) {
	e := NewNamespaceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "default",
			"creationTimestamp": time.Now().Add(-30 * 24 * time.Hour).Format(time.RFC3339),
		},
		"status": map[string]any{
			"phase": "Active",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "default", result.Cells[0])
	assert.Equal(t, "Active", result.Cells[1])
	assert.NotEmpty(t, result.Cells[2])
}

func TestNamespaceExtractor_Extract_Terminating(t *testing.T) {
	e := NewNamespaceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "old-namespace",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"phase": "Terminating",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "old-namespace", result.Cells[0])
	assert.Equal(t, "Terminating", result.Cells[1])
}

func TestNamespaceExtractor_Extract_DefaultStatus(t *testing.T) {
	e := NewNamespaceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "new-ns",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		// No status
	}

	result := e.Extract(obj)

	assert.Equal(t, "Active", result.Cells[1]) // Default
}

// ConfigMap Tests

func TestNewConfigMapExtractor(t *testing.T) {
	e := NewConfigMapExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "DATA", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestConfigMapExtractor_Extract(t *testing.T) {
	e := NewConfigMapExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "app-config",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"data": map[string]any{
			"config.yaml":   "key: value",
			"settings.json": "{}",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "app-config", result.Cells[0])
	assert.Equal(t, "2", result.Cells[1])
}

func TestConfigMapExtractor_Extract_WithBinaryData(t *testing.T) {
	e := NewConfigMapExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "mixed-config",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"data": map[string]any{
			"config.yaml": "key: value",
		},
		"binaryData": map[string]any{
			"cert.pem": "base64data",
			"key.pem":  "base64data",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "3", result.Cells[1]) // 1 data + 2 binaryData
}

func TestConfigMapExtractor_Extract_Empty(t *testing.T) {
	e := NewConfigMapExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty-config",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "0", result.Cells[1])
}

// Secret Tests

func TestNewSecretExtractor(t *testing.T) {
	e := NewSecretExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "TYPE", columns[1].Name)
	assert.Equal(t, "DATA", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestSecretExtractor_Extract_Opaque(t *testing.T) {
	e := NewSecretExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-secret",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"type": "Opaque",
		"data": map[string]any{
			"username": "base64user",
			"password": "base64pass",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "my-secret", result.Cells[0])
	assert.Equal(t, "Opaque", result.Cells[1])
	assert.Equal(t, "2", result.Cells[2])
}

func TestSecretExtractor_Extract_TLS(t *testing.T) {
	e := NewSecretExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "tls-secret",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"type": "kubernetes.io/tls",
		"data": map[string]any{
			"tls.crt": "base64cert",
			"tls.key": "base64key",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "kubernetes.io/tls", result.Cells[1])
	assert.Equal(t, "2", result.Cells[2])
}

func TestSecretExtractor_Extract_DefaultType(t *testing.T) {
	e := NewSecretExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "typeless-secret",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"data": map[string]any{
			"key": "value",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Opaque", result.Cells[1]) // Default type
}

// PersistentVolume Tests

func TestNewPersistentVolumeExtractor(t *testing.T) {
	e := NewPersistentVolumeExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 11)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "CAPACITY", columns[1].Name)
	assert.Equal(t, "ACCESS MODES", columns[2].Name)
	assert.Equal(t, "RECLAIM POLICY", columns[3].Name)
	assert.Equal(t, "STATUS", columns[4].Name)
	assert.Equal(t, "CLAIM", columns[5].Name)
	assert.Equal(t, "STORAGECLASS", columns[6].Name)
	assert.Equal(t, "VOLUMEMODE", columns[10].Name)
	assert.Equal(t, int32(1), columns[10].Priority) // Wide
}

func TestPersistentVolumeExtractor_Extract_Bound(t *testing.T) {
	e := NewPersistentVolumeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pv-1",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"capacity": map[string]any{
				"storage": "10Gi",
			},
			"accessModes":                   []any{"ReadWriteOnce"},
			"persistentVolumeReclaimPolicy": "Delete",
			"storageClassName":              "standard",
			"volumeMode":                    "Filesystem",
			"claimRef": map[string]any{
				"namespace": "default",
				"name":      "my-pvc",
			},
		},
		"status": map[string]any{
			"phase": "Bound",
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 11)

	assert.Equal(t, "pv-1", result.Cells[0])
	assert.Equal(t, "10Gi", result.Cells[1])
	assert.Equal(t, "RWO", result.Cells[2])
	assert.Equal(t, "Delete", result.Cells[3])
	assert.Equal(t, "Bound", result.Cells[4])
	assert.Equal(t, "default/my-pvc", result.Cells[5])
	assert.Equal(t, "standard", result.Cells[6])
	assert.Equal(t, "Filesystem", result.Cells[10])
}

func TestPersistentVolumeExtractor_Extract_Available(t *testing.T) {
	e := NewPersistentVolumeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pv-available",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"capacity": map[string]any{
				"storage": "5Gi",
			},
			"accessModes":                   []any{"ReadWriteMany", "ReadOnlyMany"},
			"persistentVolumeReclaimPolicy": "Retain",
			"storageClassName":              "nfs",
		},
		"status": map[string]any{
			"phase": "Available",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Available", result.Cells[4])
	assert.Equal(t, "RWX,ROX", result.Cells[2])
	assert.Equal(t, "<none>", result.Cells[5]) // No claim
}

func TestPersistentVolumeExtractor_Extract_BlockMode(t *testing.T) {
	e := NewPersistentVolumeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "block-pv",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"capacity": map[string]any{
				"storage": "100Gi",
			},
			"accessModes": []any{"ReadWriteOncePod"},
			"volumeMode":  "Block",
		},
		"status": map[string]any{
			"phase": "Available",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "RWOP", result.Cells[2])
	assert.Equal(t, "Block", result.Cells[10])
}

// PersistentVolumeClaim Tests

func TestNewPersistentVolumeClaimExtractor(t *testing.T) {
	e := NewPersistentVolumeClaimExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 9)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "STATUS", columns[1].Name)
	assert.Equal(t, "VOLUME", columns[2].Name)
	assert.Equal(t, "CAPACITY", columns[3].Name)
	assert.Equal(t, "ACCESS MODES", columns[4].Name)
	assert.Equal(t, "STORAGECLASS", columns[5].Name)
	assert.Equal(t, "VOLUMEMODE", columns[8].Name)
	assert.Equal(t, int32(1), columns[8].Priority) // Wide
}

func TestPersistentVolumeClaimExtractor_Extract_Bound(t *testing.T) {
	e := NewPersistentVolumeClaimExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-pvc",
			"namespace":         "default",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"accessModes":      []any{"ReadWriteOnce"},
			"volumeName":       "pv-1",
			"storageClassName": "standard",
			"resources": map[string]any{
				"requests": map[string]any{
					"storage": "10Gi",
				},
			},
		},
		"status": map[string]any{
			"phase":       "Bound",
			"accessModes": []any{"ReadWriteOnce"},
			"capacity": map[string]any{
				"storage": "10Gi",
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 9)

	assert.Equal(t, "my-pvc", result.Cells[0])
	assert.Equal(t, "Bound", result.Cells[1])
	assert.Equal(t, "pv-1", result.Cells[2])
	assert.Equal(t, "10Gi", result.Cells[3])
	assert.Equal(t, "RWO", result.Cells[4])
	assert.Equal(t, "standard", result.Cells[5])
	assert.Equal(t, "Filesystem", result.Cells[8]) // Default
}

func TestPersistentVolumeClaimExtractor_Extract_Pending(t *testing.T) {
	e := NewPersistentVolumeClaimExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pending-pvc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"accessModes":      []any{"ReadWriteOnce"},
			"storageClassName": "slow-provision",
		},
		"status": map[string]any{
			"phase": "Pending",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Pending", result.Cells[1])
	assert.Equal(t, "<none>", result.Cells[2]) // No volume
	assert.Equal(t, "<none>", result.Cells[3]) // No capacity yet
	assert.Equal(t, "RWO", result.Cells[4])    // From spec
}

func TestPersistentVolumeClaimExtractor_Extract_BlockMode(t *testing.T) {
	e := NewPersistentVolumeClaimExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "block-pvc",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"accessModes": []any{"ReadWriteOncePod"},
			"volumeMode":  "Block",
		},
		"status": map[string]any{
			"phase": "Bound",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "RWOP", result.Cells[4])
	assert.Equal(t, "Block", result.Cells[8])
}

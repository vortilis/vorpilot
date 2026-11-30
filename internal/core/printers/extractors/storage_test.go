// storage_test.go contains tests for storage/ extractors:
// StorageClass, VolumeAttributesClass, CSINode, CSIDriver, CSIStorageCapacity, VolumeAttachment
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// StorageClass Tests

func TestNewStorageClassExtractor(t *testing.T) {
	e := NewStorageClassExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 6)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "PROVISIONER", columns[1].Name)
	assert.Equal(t, "RECLAIMPOLICY", columns[2].Name)
	assert.Equal(t, "VOLUMEBINDINGMODE", columns[3].Name)
	assert.Equal(t, "ALLOWVOLUMEEXPANSION", columns[4].Name)
	assert.Equal(t, "AGE", columns[5].Name)
}

func TestStorageClassExtractor_Extract(t *testing.T) {
	e := NewStorageClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "standard",
			"creationTimestamp": time.Now().Add(-30 * 24 * time.Hour).Format(time.RFC3339),
		},
		"provisioner":          "kubernetes.io/gce-pd",
		"reclaimPolicy":        "Delete",
		"volumeBindingMode":    "Immediate",
		"allowVolumeExpansion": true,
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 6)

	assert.Equal(t, "standard", result.Cells[0])
	assert.Equal(t, "kubernetes.io/gce-pd", result.Cells[1])
	assert.Equal(t, "Delete", result.Cells[2])
	assert.Equal(t, "Immediate", result.Cells[3])
	assert.Equal(t, "true", result.Cells[4])
}

func TestStorageClassExtractor_Extract_Default(t *testing.T) {
	e := NewStorageClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "standard",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"annotations": map[string]any{
				"storageclass.kubernetes.io/is-default-class": "true",
			},
		},
		"provisioner": "kubernetes.io/gce-pd",
	}

	result := e.Extract(obj)

	assert.Equal(t, "standard (default)", result.Cells[0]) // NAME with default marker
}

func TestStorageClassExtractor_Extract_BetaDefaultAnnotation(t *testing.T) {
	e := NewStorageClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "fast",
			"creationTimestamp": time.Now().Format(time.RFC3339),
			"annotations": map[string]any{
				"storageclass.beta.kubernetes.io/is-default-class": "true",
			},
		},
		"provisioner": "kubernetes.io/aws-ebs",
	}

	result := e.Extract(obj)

	assert.Equal(t, "fast (default)", result.Cells[0])
}

func TestStorageClassExtractor_Extract_Defaults(t *testing.T) {
	e := NewStorageClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "minimal",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"provisioner": "csi.example.com",
		// No reclaimPolicy, volumeBindingMode, or allowVolumeExpansion
	}

	result := e.Extract(obj)

	assert.Equal(t, "Delete", result.Cells[2])    // Default reclaimPolicy
	assert.Equal(t, "Immediate", result.Cells[3]) // Default volumeBindingMode
	assert.Equal(t, "false", result.Cells[4])     // Default allowVolumeExpansion
}

func TestStorageClassExtractor_Extract_WaitForFirstConsumer(t *testing.T) {
	e := NewStorageClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "local-storage",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"provisioner":       "kubernetes.io/no-provisioner",
		"reclaimPolicy":     "Retain",
		"volumeBindingMode": "WaitForFirstConsumer",
	}

	result := e.Extract(obj)

	assert.Equal(t, "Retain", result.Cells[2])
	assert.Equal(t, "WaitForFirstConsumer", result.Cells[3])
}

// VolumeAttributesClass Tests

func TestNewVolumeAttributesClassExtractor(t *testing.T) {
	e := NewVolumeAttributesClassExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "DRIVERNAME", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestVolumeAttributesClassExtractor_Extract(t *testing.T) {
	e := NewVolumeAttributesClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "silver",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"driverName": "disk.csi.azure.com",
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "silver", result.Cells[0])
	assert.Equal(t, "disk.csi.azure.com", result.Cells[1])
}

func TestVolumeAttributesClassExtractor_Extract_NoDriver(t *testing.T) {
	e := NewVolumeAttributesClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[1])
}

// CSINode Tests

func TestNewCSINodeExtractor(t *testing.T) {
	e := NewCSINodeExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "DRIVERS", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestCSINodeExtractor_Extract(t *testing.T) {
	e := NewCSINodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "worker-1",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"drivers": []any{
				map[string]any{"name": "ebs.csi.aws.com"},
				map[string]any{"name": "efs.csi.aws.com"},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "worker-1", result.Cells[0])
	assert.Equal(t, "2", result.Cells[1]) // 2 drivers
}

func TestCSINodeExtractor_Extract_NoDrivers(t *testing.T) {
	e := NewCSINodeExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "worker-2",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{},
	}

	result := e.Extract(obj)

	assert.Equal(t, "0", result.Cells[1])
}

// CSIDriver Tests

func TestNewCSIDriverExtractor(t *testing.T) {
	e := NewCSIDriverExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 8)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "ATTACHREQUIRED", columns[1].Name)
	assert.Equal(t, "PODINFOONMOUNT", columns[2].Name)
	assert.Equal(t, "STORAGECAPACITY", columns[3].Name)
	assert.Equal(t, "TOKENREQUESTS", columns[4].Name)
	assert.Equal(t, "REQUIRESREPUBLISH", columns[5].Name)
	assert.Equal(t, "MODES", columns[6].Name)
	assert.Equal(t, "AGE", columns[7].Name)
}

func TestCSIDriverExtractor_Extract(t *testing.T) {
	e := NewCSIDriverExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "ebs.csi.aws.com",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"attachRequired":  true,
			"podInfoOnMount":  true,
			"storageCapacity": true,
			"tokenRequests": []any{
				map[string]any{"audience": "sts.amazonaws.com"},
			},
			"requiresRepublish":    false,
			"volumeLifecycleModes": []any{"Persistent"},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 8)

	assert.Equal(t, "ebs.csi.aws.com", result.Cells[0])
	assert.Equal(t, "true", result.Cells[1])              // ATTACHREQUIRED
	assert.Equal(t, "true", result.Cells[2])              // PODINFOONMOUNT
	assert.Equal(t, "true", result.Cells[3])              // STORAGECAPACITY
	assert.Equal(t, "sts.amazonaws.com", result.Cells[4]) // TOKENREQUESTS
	assert.Equal(t, "false", result.Cells[5])             // REQUIRESREPUBLISH
	assert.Equal(t, "Persistent", result.Cells[6])        // MODES
}

func TestCSIDriverExtractor_Extract_Defaults(t *testing.T) {
	e := NewCSIDriverExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "minimal.csi.example.com",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{},
	}

	result := e.Extract(obj)

	assert.Equal(t, "true", result.Cells[1])       // ATTACHREQUIRED defaults to true
	assert.Equal(t, "false", result.Cells[2])      // PODINFOONMOUNT defaults to false
	assert.Equal(t, "false", result.Cells[3])      // STORAGECAPACITY defaults to false
	assert.Equal(t, "<none>", result.Cells[4])     // TOKENREQUESTS
	assert.Equal(t, "false", result.Cells[5])      // REQUIRESREPUBLISH defaults to false
	assert.Equal(t, "Persistent", result.Cells[6]) // MODES defaults to Persistent
}

func TestCSIDriverExtractor_Extract_MultipleModes(t *testing.T) {
	e := NewCSIDriverExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "secrets.csi.example.com",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"attachRequired":       false,
			"podInfoOnMount":       true,
			"volumeLifecycleModes": []any{"Persistent", "Ephemeral"},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "false", result.Cells[1])
	assert.Equal(t, "Persistent,Ephemeral", result.Cells[6])
}

// CSIStorageCapacity Tests

func TestNewCSIStorageCapacityExtractor(t *testing.T) {
	e := NewCSIStorageCapacityExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "STORAGECLASS", columns[1].Name)
	assert.Equal(t, "CAPACITY", columns[2].Name)
}

func TestCSIStorageCapacityExtractor_Extract(t *testing.T) {
	e := NewCSIStorageCapacityExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "csisc-abc123",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"storageClassName": "fast",
		"capacity":         "100Gi",
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "csisc-abc123", result.Cells[0])
	assert.Equal(t, "fast", result.Cells[1])
	assert.Equal(t, "100Gi", result.Cells[2])
}

func TestCSIStorageCapacityExtractor_Extract_NoCapacity(t *testing.T) {
	e := NewCSIStorageCapacityExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "empty-capacity",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"storageClassName": "standard",
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[2])
}

// VolumeAttachment Tests

func TestNewVolumeAttachmentExtractor(t *testing.T) {
	e := NewVolumeAttachmentExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 6)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "ATTACHER", columns[1].Name)
	assert.Equal(t, "PV", columns[2].Name)
	assert.Equal(t, "NODE", columns[3].Name)
	assert.Equal(t, "ATTACHED", columns[4].Name)
	assert.Equal(t, "AGE", columns[5].Name)
}

func TestVolumeAttachmentExtractor_Extract(t *testing.T) {
	e := NewVolumeAttachmentExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "csi-abc123",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"attacher": "ebs.csi.aws.com",
			"source": map[string]any{
				"persistentVolumeName": "pvc-12345",
			},
			"nodeName": "worker-1",
		},
		"status": map[string]any{
			"attached": true,
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 6)

	assert.Equal(t, "csi-abc123", result.Cells[0])
	assert.Equal(t, "ebs.csi.aws.com", result.Cells[1])
	assert.Equal(t, "pvc-12345", result.Cells[2])
	assert.Equal(t, "worker-1", result.Cells[3])
	assert.Equal(t, "true", result.Cells[4])
}

func TestVolumeAttachmentExtractor_Extract_NotAttached(t *testing.T) {
	e := NewVolumeAttachmentExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pending-attach",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"attacher": "disk.csi.azure.com",
			"source": map[string]any{
				"persistentVolumeName": "pvc-67890",
			},
			"nodeName": "node-2",
		},
		"status": map[string]any{
			"attached": false,
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "false", result.Cells[4])
}

func TestVolumeAttachmentExtractor_Extract_InlineVolume(t *testing.T) {
	e := NewVolumeAttachmentExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "inline-attach",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"attacher": "secrets.csi.example.com",
			"source": map[string]any{
				"inlineVolumeSpec": map[string]any{
					"driver":       "secrets.csi.example.com",
					"volumeHandle": "secret-123",
				},
			},
			"nodeName": "node-1",
		},
		"status": map[string]any{
			"attached": true,
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<inline>", result.Cells[2]) // PV shows <inline>
}

func TestVolumeAttachmentExtractor_Extract_NoStatus(t *testing.T) {
	e := NewVolumeAttachmentExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "new-attach",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"attacher": "csi.example.com",
			"source": map[string]any{
				"persistentVolumeName": "pvc-new",
			},
			"nodeName": "node-3",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "false", result.Cells[4]) // Defaults to false when no status
}

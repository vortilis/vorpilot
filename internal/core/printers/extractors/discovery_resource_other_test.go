// discovery_resource_other_test.go contains tests for discovery and other extractors:
// EndpointSlice, DeviceClass, ResourceClaim, ResourceClaimTemplate, ResourceSlice,
// DeviceTaintRule, StorageVersion, StorageVersionMigration
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// EndpointSlice Tests

func TestNewEndpointSliceExtractor(t *testing.T) {
	e := NewEndpointSliceExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 5)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "ADDRESSTYPE", columns[1].Name)
	assert.Equal(t, "PORTS", columns[2].Name)
	assert.Equal(t, "ENDPOINTS", columns[3].Name)
	assert.Equal(t, "AGE", columns[4].Name)
}

func TestEndpointSliceExtractor_Extract(t *testing.T) {
	e := NewEndpointSliceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "my-service-abc12",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"addressType": "IPv4",
		"ports": []any{
			map[string]any{
				"name":     "http",
				"port":     float64(80),
				"protocol": "TCP",
			},
			map[string]any{
				"name":     "https",
				"port":     float64(443),
				"protocol": "TCP",
			},
		},
		"endpoints": []any{
			map[string]any{
				"addresses": []any{"10.0.0.1", "10.0.0.2"},
				"conditions": map[string]any{
					"ready": true,
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 5)

	assert.Equal(t, "my-service-abc12", result.Cells[0])
	assert.Equal(t, "IPv4", result.Cells[1])
	assert.Equal(t, "http/80,https/443", result.Cells[2])
	assert.Equal(t, "10.0.0.1,10.0.0.2", result.Cells[3])
}

func TestEndpointSliceExtractor_Extract_ManyEndpoints(t *testing.T) {
	e := NewEndpointSliceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "large-service",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"addressType": "IPv4",
		"ports": []any{
			map[string]any{"port": float64(80)},
		},
		"endpoints": []any{
			map[string]any{
				"addresses": []any{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5"},
			},
		},
	}

	result := e.Extract(obj)

	// Should show max 3 + "N more..."
	assert.Contains(t, result.Cells[3], "10.0.0.1")
	assert.Contains(t, result.Cells[3], "10.0.0.2")
	assert.Contains(t, result.Cells[3], "10.0.0.3")
	assert.Contains(t, result.Cells[3], "2 more...")
}

func TestEndpointSliceExtractor_Extract_IPv6(t *testing.T) {
	e := NewEndpointSliceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "ipv6-service",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"addressType": "IPv6",
		"endpoints": []any{
			map[string]any{
				"addresses": []any{"2001:db8::1"},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "IPv6", result.Cells[1])
	assert.Equal(t, "2001:db8::1", result.Cells[3])
}

// DeviceClass Tests

func TestNewDeviceClassExtractor(t *testing.T) {
	e := NewDeviceClassExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 2)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "AGE", columns[1].Name)
}

func TestDeviceClassExtractor_Extract(t *testing.T) {
	e := NewDeviceClassExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "gpu.nvidia.com",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 2)

	assert.Equal(t, "gpu.nvidia.com", result.Cells[0])
	assert.NotEmpty(t, result.Cells[1])
}

// ResourceClaim Tests

func TestNewResourceClaimExtractor(t *testing.T) {
	e := NewResourceClaimExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 3)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "STATE", columns[1].Name)
	assert.Equal(t, "AGE", columns[2].Name)
}

func TestResourceClaimExtractor_Extract_Allocated(t *testing.T) {
	e := NewResourceClaimExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "gpu-claim",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"allocation": map[string]any{
				"resourceHandles": []any{
					map[string]any{"data": "gpu-0"},
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 3)

	assert.Equal(t, "gpu-claim", result.Cells[0])
	assert.Equal(t, "allocated", result.Cells[1])
}

func TestResourceClaimExtractor_Extract_Reserved(t *testing.T) {
	e := NewResourceClaimExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "reserved-claim",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"allocation": map[string]any{
				"resourceHandles": []any{},
			},
			"reservedFor": []any{
				map[string]any{
					"resource": "pods",
					"name":     "my-pod",
				},
			},
		},
	}

	result := e.Extract(obj)

	// kubectl's resourceClaimState: a reserved claim is allocated too.
	assert.Equal(t, "allocated,reserved", result.Cells[1])
}

func TestResourceClaimExtractor_Extract_Pending(t *testing.T) {
	e := NewResourceClaimExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pending-claim",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "pending", result.Cells[1])
}

func TestResourceClaimExtractor_Extract_Deleted(t *testing.T) {
	e := NewResourceClaimExtractor()
	deleting := time.Now().Format(time.RFC3339)

	unallocated := map[string]any{
		"metadata": map[string]any{"name": "gone", "deletionTimestamp": deleting},
	}
	assert.Equal(t, "deleted", e.Extract(unallocated).Cells[1], "a claim being deleted is not pending")

	allocated := map[string]any{
		"metadata": map[string]any{"name": "draining", "deletionTimestamp": deleting},
		"status": map[string]any{
			"allocation":  map[string]any{"devices": map[string]any{}},
			"reservedFor": []any{map[string]any{"resource": "pods", "name": "p"}},
		},
	}
	assert.Equal(t, "deleted,allocated,reserved", e.Extract(allocated).Cells[1])
}

// ResourceClaimTemplate Tests

func TestNewResourceClaimTemplateExtractor(t *testing.T) {
	e := NewResourceClaimTemplateExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 2)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "AGE", columns[1].Name)
}

func TestResourceClaimTemplateExtractor_Extract(t *testing.T) {
	e := NewResourceClaimTemplateExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "gpu-template",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 2)

	assert.Equal(t, "gpu-template", result.Cells[0])
	assert.NotEmpty(t, result.Cells[1])
}

// ResourceSlice Tests

func TestNewResourceSliceExtractor(t *testing.T) {
	e := NewResourceSliceExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 5)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "NODENAME", columns[1].Name)
	assert.Equal(t, "DRIVER", columns[2].Name)
	assert.Equal(t, "POOL", columns[3].Name)
	assert.Equal(t, "AGE", columns[4].Name)
}

func TestResourceSliceExtractor_Extract(t *testing.T) {
	e := NewResourceSliceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "worker-1-gpu-slice",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"nodeName": "worker-1",
			"driver":   "gpu.nvidia.com",
			"pool":     map[string]any{"name": "worker-1", "generation": int64(1), "resourceSliceCount": int64(1)},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 5)

	assert.Equal(t, "worker-1-gpu-slice", result.Cells[0])
	assert.Equal(t, "worker-1", result.Cells[1])
	assert.Equal(t, "gpu.nvidia.com", result.Cells[2])
	assert.Equal(t, "worker-1", result.Cells[3])
}

func TestResourceSliceExtractor_Extract_NoNode(t *testing.T) {
	e := NewResourceSliceExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "cluster-wide-slice",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"driver": "network.example.com",
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[1])
	assert.Equal(t, "network.example.com", result.Cells[2])
	assert.Equal(t, "<none>", result.Cells[3])
}

// DeviceTaintRule Tests

func TestNewDeviceTaintRuleExtractor(t *testing.T) {
	e := NewDeviceTaintRuleExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = column.Name
	}
	assert.Equal(t, []string{"NAME", "KEY", "VALUE", "EFFECT", "TIMEADDED", "AGE"}, names)
}

func TestDeviceTaintRuleExtractor_Extract(t *testing.T) {
	e := NewDeviceTaintRuleExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "gpu-maintenance",
			"creationTimestamp": time.Now().Add(-2 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"deviceSelector": map[string]any{"driver": "gpu.example.com"},
			"taint": map[string]any{
				"key": "example.com/maintenance", "value": "planned", "effect": "NoExecute",
				"timeAdded": time.Now().Add(-90 * time.Minute).Format(time.RFC3339),
			},
		},
	}

	result := e.Extract(obj)
	assert.Equal(t, []string{"gpu-maintenance", "example.com/maintenance", "planned", "NoExecute", "90m", "120m"}, result.Cells)
}

func TestDeviceTaintRuleExtractor_Extract_NoTaintFields(t *testing.T) {
	e := NewDeviceTaintRuleExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "bare",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{"taint": map[string]any{"key": "k", "effect": "NoSchedule"}},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 6)
	assert.Equal(t, "<none>", result.Cells[2], "no value")
	assert.Equal(t, "<none>", result.Cells[4], "no timeAdded")
}

// StorageVersion Tests

func TestNewStorageVersionExtractor(t *testing.T) {
	e := NewStorageVersionExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "COMMONENCODINGVERSION", columns[1].Name)
	assert.Equal(t, "STORAGEVERSIONS", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestStorageVersionExtractor_Extract(t *testing.T) {
	e := NewStorageVersionExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "apps.deployments",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"commonEncodingVersion": "v1",
			"storageVersions": []any{
				map[string]any{
					"apiServerID":     "apiserver-1",
					"encodingVersion": "v1",
				},
				map[string]any{
					"apiServerID":     "apiserver-2",
					"encodingVersion": "v1",
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "apps.deployments", result.Cells[0])
	assert.Equal(t, "v1", result.Cells[1])
	assert.Equal(t, "v1", result.Cells[2]) // Deduplicated
}

func TestStorageVersionExtractor_Extract_MultipleVersions(t *testing.T) {
	e := NewStorageVersionExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "migrating.resource",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"status": map[string]any{
			"storageVersions": []any{
				map[string]any{
					"apiServerID":     "apiserver-1",
					"encodingVersion": "v1beta1",
				},
				map[string]any{
					"apiServerID":     "apiserver-2",
					"encodingVersion": "v1",
				},
			},
		},
	}

	result := e.Extract(obj)

	// Multiple different versions
	assert.Contains(t, result.Cells[2], "v1beta1")
	assert.Contains(t, result.Cells[2], "v1")
}

// StorageVersionMigration Tests

func TestNewStorageVersionMigrationExtractor(t *testing.T) {
	e := NewStorageVersionMigrationExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 4)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "RESOURCE", columns[1].Name)
	assert.Equal(t, "STATUS", columns[2].Name)
	assert.Equal(t, "AGE", columns[3].Name)
}

func TestStorageVersionMigrationExtractor_Extract_Succeeded(t *testing.T) {
	e := NewStorageVersionMigrationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "migrate-deployments",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"resource": map[string]any{
				"group":    "apps",
				"version":  "v1",
				"resource": "deployments",
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Succeeded",
					"status": "True",
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 4)

	assert.Equal(t, "migrate-deployments", result.Cells[0])
	assert.Equal(t, "apps/v1/deployments", result.Cells[1])
	assert.Equal(t, "Succeeded", result.Cells[2])
}

func TestStorageVersionMigrationExtractor_Extract_Running(t *testing.T) {
	e := NewStorageVersionMigrationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "migrate-secrets",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"resource": map[string]any{
				"version":  "v1",
				"resource": "secrets",
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Running",
					"status": "True",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "v1/secrets", result.Cells[1])
	assert.Equal(t, "Running", result.Cells[2])
}

func TestStorageVersionMigrationExtractor_Extract_Failed(t *testing.T) {
	e := NewStorageVersionMigrationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "failed-migration",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"resource": map[string]any{
				"resource": "pods",
			},
		},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{
					"type":   "Failed",
					"status": "True",
					"reason": "TooManyErrors",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "pods", result.Cells[1])
	assert.Equal(t, "Failed", result.Cells[2])
}

// v1beta1 and v1 name the migrated resource with a GroupResource: no version.
func TestStorageVersionMigrationExtractor_Extract_GroupResource(t *testing.T) {
	e := NewStorageVersionMigrationExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "migrate-deployments",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"resource": map[string]any{"group": "apps", "resource": "deployments"},
		},
	}

	assert.Equal(t, "deployments.apps", e.Extract(obj).Cells[1])
}

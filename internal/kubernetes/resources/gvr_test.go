package resources

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// TestParseGVRFallback_CriticalResources checks that all 15 critical
// resources parse correctly from the fallback mapping.
func TestParseGVRFallback_CriticalResources(t *testing.T) {
	tests := []struct {
		resourceType string
		expectedGVR  schema.GroupVersionResource
	}{
		// Core resources (v1)
		{"pods", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}},
		{"services", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}},
		{"namespaces", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}},
		{"nodes", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "nodes"}},
		{"configmaps", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}},
		{"secrets", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}},
		{"persistentvolumes", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"}},
		{"persistentvolumeclaims", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}},
		{"endpoints", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "endpoints"}},

		// Apps resources (apps/v1)
		{"deployments", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}},
		{"replicasets", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}},
		{"statefulsets", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}},
		{"daemonsets", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}},

		// Batch resources (batch/v1)
		{"jobs", schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}},
		{"cronjobs", schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}},
	}

	for _, tt := range tests {
		t.Run(tt.resourceType, func(t *testing.T) {
			gvr, err := ParseGVRFallback(tt.resourceType)
			require.NoError(t, err, "ParseGVRFallback should not return error for critical resource")
			assert.Equal(t, tt.expectedGVR, gvr, "GVR should match expected value")
		})
	}
}

// TestParseGVRFallback_NonCriticalResource checks that resources NOT in the
// fallback mapping return an error.
func TestParseGVRFallback_NonCriticalResource(t *testing.T) {
	nonCriticalResources := []string{
		"ingresses",       // networking.k8s.io/v1 - not in fallback
		"customresources", // example.com/v1 (CRD) - not in fallback
		"limitranges",     // core/v1 - non-critical resource
		"resourcequotas",  // core/v1 - non-critical resource
		"serviceaccounts", // core/v1 - non-critical resource
		"roles",           // rbac.authorization.k8s.io/v1 - not in fallback
		"rolebindings",    // rbac.authorization.k8s.io/v1 - not in fallback
		"",                // empty string - invalid input
		"nonexistent",     // nonexistent resource
	}

	for _, resourceType := range nonCriticalResources {
		t.Run(resourceType, func(t *testing.T) {
			gvr, err := ParseGVRFallback(resourceType)

			// Check that an error is returned
			assert.Error(t, err, "ParseGVRFallback should return error for non-critical resource")

			// Check that the error message carries useful information
			assert.Contains(t, err.Error(), "not found in fallback mapping",
				"Error message should indicate resource not in fallback")

			// Check that the GVR is empty
			assert.Equal(t, schema.GroupVersionResource{}, gvr,
				"GVR should be empty for non-critical resource")
		})
	}
}

// TestFallbackResourceTypes checks that FallbackResourceTypes() returns the
// correct list of all supported resource types.
func TestFallbackResourceTypes(t *testing.T) {
	types := FallbackResourceTypes()

	// Check the count
	assert.Equal(t, 15, len(types), "Should return exactly 15 resource types")

	// Check that all critical resources are present
	expectedResources := []string{
		// Core
		"pods", "services", "namespaces", "nodes",
		"configmaps", "secrets", "persistentvolumes", "persistentvolumeclaims", "endpoints",
		// Apps
		"deployments", "replicasets", "statefulsets", "daemonsets",
		// Batch
		"jobs", "cronjobs",
	}

	for _, expected := range expectedResources {
		assert.Contains(t, types, expected,
			"FallbackResourceTypes should contain %s", expected)
	}

	// Check that the list is unique (no duplicates)
	seen := make(map[string]bool)
	for _, typ := range types {
		assert.False(t, seen[typ], "duplicate resource type found: %s", typ)
		seen[typ] = true
	}

	// Check that the list is sorted (for consistency)
	for i := 0; i < len(types)-1; i++ {
		assert.True(t, types[i] < types[i+1],
			"FallbackResourceTypes should return sorted list, but %s >= %s",
			types[i], types[i+1])
	}
}

// TestIsInFallback checks that IsInFallback() correctly reports whether a
// resource type is in the fallback mapping.
func TestIsInFallback(t *testing.T) {
	tests := []struct {
		resourceType string
		expected     bool
	}{
		// Resources IN fallback - should return true
		{"pods", true},
		{"services", true},
		{"deployments", true},
		{"statefulsets", true},
		{"jobs", true},
		{"cronjobs", true},
		{"configmaps", true},
		{"secrets", true},

		// Resources NOT in fallback - should return false
		{"ingresses", false},
		{"customresources", false},
		{"endpoints", true},
		{"limitranges", false},
		{"", false}, // empty string
		{"nonexistent", false},
	}

	for _, tt := range tests {
		t.Run(tt.resourceType, func(t *testing.T) {
			result := IsInFallback(tt.resourceType)
			assert.Equal(t, tt.expected, result,
				"IsInFallback(%q) should return %v", tt.resourceType, tt.expected)
		})
	}
}

// TestGetFallbackCount checks that GetFallbackCount() returns the correct
// number of resources in the fallback mapping.
func TestGetFallbackCount(t *testing.T) {
	count := GetFallbackCount()
	assert.Equal(t, 15, count, "GetFallbackCount should return 15")

	// Extra check: count must match the real map size
	assert.Equal(t, len(FallbackResourceTypeToGVR), count,
		"GetFallbackCount should match actual map size")
}

// TestFallbackMapping_Completeness checks that all GVRs in the fallback mapping
// are valid and follow the expected conventions.
func TestFallbackMapping_Completeness(t *testing.T) {
	// Check that the map is not empty
	require.NotEmpty(t, FallbackResourceTypeToGVR,
		"FallbackResourceTypeToGVR should not be empty")

	// Expected resource groups
	coreResources := map[string]bool{
		"pods": true, "services": true, "namespaces": true, "nodes": true,
		"configmaps": true, "secrets": true, "endpoints": true,
		"persistentvolumes": true, "persistentvolumeclaims": true,
	}
	appsResources := map[string]bool{
		"deployments": true, "replicasets": true,
		"statefulsets": true, "daemonsets": true,
	}
	batchResources := map[string]bool{
		"jobs": true, "cronjobs": true,
	}

	// Check every resource in the fallback mapping
	for resourceType, gvr := range FallbackResourceTypeToGVR {
		t.Run(resourceType, func(t *testing.T) {
			// Version must always be v1 (stable APIs)
			assert.Equal(t, "v1", gvr.Version,
				"Resource %s should use stable v1 version", resourceType)

			// Resource must not be empty
			assert.NotEmpty(t, gvr.Resource,
				"Resource field should not be empty for %s", resourceType)

			// Resource must match resourceType (lowercase, plural)
			assert.Equal(t, resourceType, gvr.Resource,
				"Resource field should match resourceType for %s", resourceType)

			// Check Group depending on the resource type
			if coreResources[resourceType] {
				assert.Equal(t, "", gvr.Group,
					"Core resource %s should have empty group", resourceType)
			} else if appsResources[resourceType] {
				assert.Equal(t, "apps", gvr.Group,
					"Apps resource %s should have 'apps' group", resourceType)
			} else if batchResources[resourceType] {
				assert.Equal(t, "batch", gvr.Group,
					"Batch resource %s should have 'batch' group", resourceType)
			} else {
				t.Errorf("Unknown resource type %s in fallback mapping", resourceType)
			}
		})
	}
}

// TestFallbackMapping_Consistency checks that the fallback mapping is
// consistent across the different helper functions.
func TestFallbackMapping_Consistency(t *testing.T) {
	// FallbackResourceTypes() must return all keys from the map
	types := FallbackResourceTypes()
	assert.Equal(t, len(FallbackResourceTypeToGVR), len(types),
		"FallbackResourceTypes should return all keys from map")

	// IsInFallback() must be consistent with FallbackResourceTypes()
	for _, resourceType := range types {
		assert.True(t, IsInFallback(resourceType),
			"IsInFallback should return true for all types from FallbackResourceTypes")
	}

	// ParseGVRFallback() must work for all types from FallbackResourceTypes()
	for _, resourceType := range types {
		gvr, err := ParseGVRFallback(resourceType)
		require.NoError(t, err,
			"ParseGVRFallback should not error for resource from FallbackResourceTypes")
		assert.NotEqual(t, schema.GroupVersionResource{}, gvr,
			"ParseGVRFallback should return non-empty GVR for %s", resourceType)
	}

	// GetFallbackCount() must match len(FallbackResourceTypes())
	assert.Equal(t, GetFallbackCount(), len(types),
		"GetFallbackCount should match length of FallbackResourceTypes")
}

// TestParseGVRFallback_ExtendedFormat tests extended format support
// for explicit group.resource specification (e.g., "events.k8s.io.events")
func TestParseGVRFallback_ExtendedFormat(t *testing.T) {
	tests := []struct {
		name         string
		resourceType string
		expectedGVR  schema.GroupVersionResource
		expectError  bool
	}{
		{
			name:         "simple format - pods",
			resourceType: "pods",
			expectedGVR:  schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"},
			expectError:  false,
		},
		{
			name:         "simple format - events (core)",
			resourceType: "events",
			expectedGVR:  schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"},
			expectError:  true, // events not in simple fallback
		},
		{
			name:         "extended format - events.k8s.io.events",
			resourceType: "events.k8s.io.events",
			expectedGVR:  schema.GroupVersionResource{Group: "events.k8s.io", Version: "v1", Resource: "events"},
			expectError:  false,
		},
		{
			name:         "extended format - apps.deployments",
			resourceType: "apps.deployments",
			expectedGVR:  schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"},
			expectError:  false,
		},
		{
			name:         "extended format - batch.jobs",
			resourceType: "batch.jobs",
			expectedGVR:  schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"},
			expectError:  false,
		},
		{
			name:         "extended format - networking.k8s.io.ingresses",
			resourceType: "networking.k8s.io.ingresses",
			expectedGVR:  schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
			expectError:  false,
		},
		{
			name:         "unknown extended format - fallback to simple",
			resourceType: "unknown.group.resources",
			expectError:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gvr, err := ParseGVRFallback(tt.resourceType)
			if tt.expectError {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedGVR, gvr)
			}
		})
	}
}

// TestFallbackGroupResourceToGVR_Coverage tests that FallbackGroupResourceToGVR
// contains all necessary extended format entries.
func TestFallbackGroupResourceToGVR_Coverage(t *testing.T) {
	// Check that all main extended format keys are present
	requiredKeys := []string{
		// Core (no prefix, for consistency)
		"pods", "services", "events", "endpoints",
		// Apps
		"apps.deployments", "apps.replicasets", "apps.statefulsets", "apps.daemonsets",
		// Batch
		"batch.jobs", "batch.cronjobs",
		// events.k8s.io (the key case for the collision)
		"events.k8s.io.events",
		// Networking
		"networking.k8s.io.ingresses", "networking.k8s.io.networkpolicies",
	}

	for _, key := range requiredKeys {
		t.Run(key, func(t *testing.T) {
			gvr, ok := FallbackGroupResourceToGVR[key]
			assert.True(t, ok, "FallbackGroupResourceToGVR should contain key %q", key)
			if ok {
				assert.NotEmpty(t, gvr.Resource, "GVR.Resource should not be empty for %q", key)
			}
		})
	}
}

// TestFallbackNamespaced pins the scope of every fallback type: the
// static tier answers IsNamespaced without discovery, so a wrong entry would
// silently drop or add the namespace column.
func TestFallbackNamespaced(t *testing.T) {
	clusterScoped := map[string]bool{"namespaces": true, "nodes": true, "persistentvolumes": true}
	for _, mapping := range []map[string]schema.GroupVersionResource{FallbackResourceTypeToGVR, FallbackGroupResourceToGVR} {
		for key, gvr := range mapping {
			if _, err := ParseGVRFallback(key); err != nil {
				// e.g. plain "events": only in the extended map, which ParseGVRFallback
				// reads for dotted keys; the scope tier answers exactly what it resolves.
				_, ok := FallbackNamespaced(key)
				assert.False(t, ok, key)
				continue
			}
			namespaced, ok := FallbackNamespaced(key)
			require.True(t, ok, key)
			assert.Equal(t, !(gvr.Group == "" && clusterScoped[gvr.Resource]), namespaced, key)
		}
	}
	for key, want := range map[string]bool{"pods": true, "nodes": false, "events.k8s.io.events": true, "apps.deployments": true} {
		namespaced, ok := FallbackNamespaced(key)
		require.True(t, ok, key)
		assert.Equal(t, want, namespaced, key)
	}
	_, ok := FallbackNamespaced("discovery.k8s.io.endpointslices")
	assert.False(t, ok, "a type outside the fallback has no static scope")
}

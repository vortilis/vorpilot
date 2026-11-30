// Package operations provides unit tests for SET_IMAGE operation.
//
// These tests verify:
// - findContainer logic (regular containers and initContainers)
// - Image format validation
// - Error handling (container not found, invalid image format)
//
// Note: Full end-to-end SET_IMAGE operations are tested in integration tests
// because fake dynamic client doesn't support Strategic Merge Patch for Unstructured.
package operations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestFindContainer_RegularContainer tests finding a regular container
func TestFindContainer_RegularContainer(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createImageTestDeployment("test", "default",
		[]interface{}{
			map[string]interface{}{"name": "nginx", "image": "nginx:1.20"},
			map[string]interface{}{"name": "sidecar", "image": "sidecar:1.0"},
		},
		nil,
	)

	isInit, err := wh.findContainer(deployment, "nginx")
	require.NoError(t, err)
	assert.False(t, isInit, "nginx should be a regular container")

	isInit, err = wh.findContainer(deployment, "sidecar")
	require.NoError(t, err)
	assert.False(t, isInit, "sidecar should be a regular container")
}

// TestFindContainer_InitContainer tests finding an initContainer
func TestFindContainer_InitContainer(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createImageTestDeployment("test", "default",
		[]interface{}{
			map[string]interface{}{"name": "nginx", "image": "nginx:1.20"},
		},
		[]interface{}{
			map[string]interface{}{"name": "init-db", "image": "busybox:1.0"},
		},
	)

	isInit, err := wh.findContainer(deployment, "init-db")
	require.NoError(t, err)
	assert.True(t, isInit, "init-db should be an initContainer")
}

// TestFindContainer_ContainerNotFound tests error when container not found
func TestFindContainer_ContainerNotFound(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createImageTestDeployment("test", "default",
		[]interface{}{
			map[string]interface{}{"name": "nginx", "image": "nginx:1.20"},
		},
		nil,
	)

	_, err := wh.findContainer(deployment, "nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "container \"nonexistent\" not found")
}

// TestFindContainer_MultipleContainers tests finding container among multiple
func TestFindContainer_MultipleContainers(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createImageTestDeployment("test", "default",
		[]interface{}{
			map[string]interface{}{"name": "app", "image": "app:1.0"},
			map[string]interface{}{"name": "nginx", "image": "nginx:1.20"},
			map[string]interface{}{"name": "redis", "image": "redis:6"},
		},
		[]interface{}{
			map[string]interface{}{"name": "init-1", "image": "init:1"},
			map[string]interface{}{"name": "init-2", "image": "init:2"},
		},
	)

	// Test finding each container
	isInit, err := wh.findContainer(deployment, "app")
	require.NoError(t, err)
	assert.False(t, isInit)

	isInit, err = wh.findContainer(deployment, "nginx")
	require.NoError(t, err)
	assert.False(t, isInit)

	isInit, err = wh.findContainer(deployment, "redis")
	require.NoError(t, err)
	assert.False(t, isInit)

	isInit, err = wh.findContainer(deployment, "init-1")
	require.NoError(t, err)
	assert.True(t, isInit)

	isInit, err = wh.findContainer(deployment, "init-2")
	require.NoError(t, err)
	assert.True(t, isInit)
}

// TestFindContainer_EmptyContainers tests error with no containers
func TestFindContainer_EmptyContainers(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createImageTestDeployment("test", "default", nil, nil)

	_, err := wh.findContainer(deployment, "nginx")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

// TestFindContainer_InvalidStructure tests error with invalid workload structure
func TestFindContainer_InvalidStructure(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	// Create workload without spec.template.spec
	deployment := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]interface{}{
				"name":      "test",
				"namespace": "default",
			},
			// Missing spec.template.spec
		},
	}

	_, err := wh.findContainer(deployment, "nginx")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get pod template spec")
}

// TestValidateImageFormat_Valid tests valid image formats
func TestValidateImageFormat_Valid(t *testing.T) {
	validImages := []string{
		"nginx",                                      // No tag (will use :latest)
		"nginx:1.21",                                 // Tag-based
		"nginx:latest",                               // Latest tag
		"nginx@sha256:abc123",                        // Digest-based
		"gcr.io/project/app:v1.0.0",                  // With registry
		"my-registry.com:5000/app:tag",               // Private registry with port
		"localhost:5000/myapp:dev",                   // Localhost registry
		"registry.io/namespace/app:1.0",              // Multi-level path
		"app:v1.2.3-alpha",                           // Semver with prerelease
		"myapp:build-123",                            // Tag with dash
		"test_app:latest",                            // Underscore in name
		"123-app:v1",                                 // Starting with digit
		"app-name:sha-abc123",                        // Complex tag
		"gcr.io/project/app@sha256:0123456789abcdef", // Registry with digest
	}

	for _, image := range validImages {
		t.Run(image, func(t *testing.T) {
			err := validateImageFormat(image)
			assert.NoError(t, err, "image should be valid: %s", image)
		})
	}
}

// TestValidateImageFormat_WithSpaces tests images with spaces (invalid)
func TestValidateImageFormat_WithSpaces(t *testing.T) {
	invalidImages := []string{
		"nginx:tag with spaces",
		"app tag:v1",
		"nginx: tag",
		"my app:latest",
	}

	for _, image := range invalidImages {
		t.Run(image, func(t *testing.T) {
			err := validateImageFormat(image)
			require.Error(t, err, "image with spaces should be invalid: %s", image)
			assert.Contains(t, err.Error(), "spaces")
		})
	}
}

// TestValidateImageFormat_EmptyAllowed tests that empty image is allowed
// (validation delegates to K8s API which will reject it)
func TestValidateImageFormat_EmptyAllowed(t *testing.T) {
	err := validateImageFormat("")
	// Empty is allowed by validateImageFormat, K8s will reject it
	assert.NoError(t, err)
}

// TestValidateImageFormat_SpecialCharsAllowed tests special chars are allowed
// (K8s will validate the actual format)
func TestValidateImageFormat_SpecialCharsAllowed(t *testing.T) {
	// These might be invalid Docker images, but validateImageFormat
	// only checks for spaces - full validation is done by K8s API
	imagesAllowedByValidator := []string{
		"nginx:tag\nwith\nnewlines", // Newlines (K8s will reject)
		"app|tag",                   // Pipe (K8s will reject)
		"app;tag",                   // Semicolon (K8s will reject)
		"app&tag",                   // Ampersand (K8s will reject)
	}

	for _, image := range imagesAllowedByValidator {
		t.Run(image, func(t *testing.T) {
			err := validateImageFormat(image)
			// No error from validateImageFormat (it only checks spaces)
			// K8s API will reject these during patch
			assert.NoError(t, err)
		})
	}
}

// TestValidateImageFormat_BothTagAndDigest tests image with both tag and digest
func TestValidateImageFormat_BothTagAndDigest(t *testing.T) {
	// This is actually valid in Docker - tag is ignored when digest is present
	image := "nginx:1.20@sha256:abc123"
	err := validateImageFormat(image)
	// Should be valid - Docker accepts this format
	assert.NoError(t, err)
}

// ===================================================================
// Test Helpers
// ===================================================================

// createImageTestDeployment creates a deployment for image tests
func createImageTestDeployment(
	name, namespace string,
	containers []interface{},
	initContainers []interface{},
) *unstructured.Unstructured {
	podSpec := make(map[string]interface{})

	if len(containers) > 0 {
		podSpec["containers"] = containers
	}

	if len(initContainers) > 0 {
		podSpec["initContainers"] = initContainers
	}

	deployment := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": namespace,
			},
			"spec": map[string]interface{}{
				"replicas": int64(1),
				"selector": map[string]interface{}{
					"matchLabels": map[string]interface{}{
						"app": name,
					},
				},
				"template": map[string]interface{}{
					"metadata": map[string]interface{}{
						"labels": map[string]interface{}{
							"app": name,
						},
					},
					"spec": podSpec,
				},
			},
		},
	}

	return deployment
}

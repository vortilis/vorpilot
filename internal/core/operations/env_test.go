// Package operations provides unit tests for SET_ENV operation.
//
// These tests verify:
// - buildEnvPatch with add/update/remove operations using $patch: delete
// - ValueFrom references (ConfigMap, Secret)
// - Container lookup in regular containers and initContainers
// - Env var name validation
// - Error handling (container not found, workload not found, invalid names)
// - Support for initContainers
// - Combined add + remove operations in single patch
package operations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// TestBuildEnvPatch_AddNewVar tests adding a new environment variable
func TestBuildEnvPatch_AddNewVar(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	addVars := []*pbv1.EnvVar{
		{Name: "NEW_VAR", Value: "production"},
	}

	patch := wh.buildEnvPatch("nginx", addVars, nil, false)

	// Extract env array from patch
	envArray := extractEnvFromPatch(t, patch, "containers")
	require.Len(t, envArray, 1)

	env := envArray[0].(map[string]interface{})
	assert.Equal(t, "NEW_VAR", env["name"])
	assert.Equal(t, "production", env["value"])
	assert.NotContains(t, env, "$patch", "should not have $patch directive for add")
}

// TestBuildEnvPatch_RemoveVar tests removing an environment variable using $patch: delete
func TestBuildEnvPatch_RemoveVar(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	removeVars := []string{"OLD_VAR"}

	patch := wh.buildEnvPatch("nginx", nil, removeVars, false)

	// Extract env array from patch
	envArray := extractEnvFromPatch(t, patch, "containers")
	require.Len(t, envArray, 1)

	env := envArray[0].(map[string]interface{})
	assert.Equal(t, "OLD_VAR", env["name"])
	assert.Equal(t, "delete", env["$patch"], "should have $patch: delete directive")
}

// TestBuildEnvPatch_CombinedAddRemove tests combined add and remove operations
func TestBuildEnvPatch_CombinedAddRemove(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	addVars := []*pbv1.EnvVar{
		{Name: "NEW", Value: "new-value"},
	}
	removeVars := []string{"OLD"}

	patch := wh.buildEnvPatch("nginx", addVars, removeVars, false)

	// Extract env array from patch
	envArray := extractEnvFromPatch(t, patch, "containers")
	require.Len(t, envArray, 2, "should have both add and delete operations")

	// Find NEW (add) and OLD (delete)
	var foundNew, foundOld bool
	for _, item := range envArray {
		env := item.(map[string]interface{})
		name := env["name"].(string)

		switch name {
		case "NEW":
			assert.Equal(t, "new-value", env["value"])
			assert.NotContains(t, env, "$patch", "NEW should not have $patch")
			foundNew = true
		case "OLD":
			assert.Equal(t, "delete", env["$patch"])
			assert.NotContains(t, env, "value", "OLD should not have value")
			foundOld = true
		}
	}

	assert.True(t, foundNew, "NEW should be in patch")
	assert.True(t, foundOld, "OLD should be in patch with $patch: delete")
}

// TestBuildEnvPatch_ConfigMapRef tests adding env var from ConfigMap
func TestBuildEnvPatch_ConfigMapRef(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	addVars := []*pbv1.EnvVar{
		{
			Name: "DB_HOST",
			ValueSource: &pbv1.EnvVar_ConfigMapRef{
				ConfigMapRef: &pbv1.ConfigMapKeyRef{
					Name: "db-config",
					Key:  "host",
				},
			},
		},
	}

	patch := wh.buildEnvPatch("nginx", addVars, nil, false)

	envArray := extractEnvFromPatch(t, patch, "containers")
	require.Len(t, envArray, 1)

	env := envArray[0].(map[string]interface{})
	assert.Equal(t, "DB_HOST", env["name"])

	// Verify valueFrom structure
	valueFrom, ok := env["valueFrom"].(map[string]interface{})
	require.True(t, ok, "valueFrom should be present")

	cmRef, ok := valueFrom["configMapKeyRef"].(map[string]interface{})
	require.True(t, ok, "configMapKeyRef should be present")

	assert.Equal(t, "db-config", cmRef["name"])
	assert.Equal(t, "host", cmRef["key"])

	// Should NOT have direct value
	_, hasValue := env["value"]
	assert.False(t, hasValue, "should not have direct value field")
}

// TestBuildEnvPatch_SecretRef tests adding env var from Secret
func TestBuildEnvPatch_SecretRef(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	addVars := []*pbv1.EnvVar{
		{
			Name: "DB_PASSWORD",
			ValueSource: &pbv1.EnvVar_SecretRef{
				SecretRef: &pbv1.SecretKeyRef{
					Name: "db-secrets",
					Key:  "password",
				},
			},
		},
	}

	patch := wh.buildEnvPatch("nginx", addVars, nil, false)

	envArray := extractEnvFromPatch(t, patch, "containers")
	require.Len(t, envArray, 1)

	env := envArray[0].(map[string]interface{})
	assert.Equal(t, "DB_PASSWORD", env["name"])

	// Verify valueFrom structure
	valueFrom, ok := env["valueFrom"].(map[string]interface{})
	require.True(t, ok, "valueFrom should be present")

	secretRef, ok := valueFrom["secretKeyRef"].(map[string]interface{})
	require.True(t, ok, "secretKeyRef should be present")

	assert.Equal(t, "db-secrets", secretRef["name"])
	assert.Equal(t, "password", secretRef["key"])

	// Should NOT have direct value
	_, hasValue := env["value"]
	assert.False(t, hasValue, "should not have direct value field")
}

// TestBuildEnvPatch_MultipleAddRemove tests multiple add and remove operations
func TestBuildEnvPatch_MultipleAddRemove(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	addVars := []*pbv1.EnvVar{
		{Name: "VAR1", Value: "value1"},
		{Name: "VAR2", Value: "value2"},
	}
	removeVars := []string{"OLD1", "OLD2"}

	patch := wh.buildEnvPatch("nginx", addVars, removeVars, false)

	envArray := extractEnvFromPatch(t, patch, "containers")
	require.Len(t, envArray, 4, "should have 2 adds + 2 deletes")

	addCount := 0
	deleteCount := 0
	for _, item := range envArray {
		env := item.(map[string]interface{})
		if patchType, ok := env["$patch"]; ok && patchType == "delete" {
			deleteCount++
		} else {
			addCount++
		}
	}

	assert.Equal(t, 2, addCount, "should have 2 add operations")
	assert.Equal(t, 2, deleteCount, "should have 2 delete operations")
}

// TestBuildEnvPatch_EmptyOperations tests patch with no operations
func TestBuildEnvPatch_EmptyOperations(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	patch := wh.buildEnvPatch("nginx", nil, nil, false)

	// Should still have container structure but no env array
	spec := patch["spec"].(map[string]interface{})
	template := spec["template"].(map[string]interface{})
	podSpec := template["spec"].(map[string]interface{})
	containers := podSpec["containers"].([]interface{})
	container := containers[0].(map[string]interface{})

	assert.Equal(t, "nginx", container["name"])
	_, hasEnv := container["env"]
	assert.False(t, hasEnv, "should not have env array when no operations")
}

// TestGetContainerEnv_RegularContainer tests getting env from regular container
func TestGetContainerEnv_RegularContainer(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createEnvTestDeployment("test-deploy", "default", []interface{}{
		map[string]interface{}{
			"name":  "nginx",
			"image": "nginx:1.20",
			"env": []interface{}{
				map[string]interface{}{"name": "ENV1", "value": "value1"},
			},
		},
	}, nil)

	currentEnv, isInit, err := wh.getContainerEnv(deployment, "nginx")
	require.NoError(t, err)
	assert.False(t, isInit, "should be regular container")
	assert.NotNil(t, currentEnv)
	assert.Len(t, currentEnv, 1)
}

// TestGetContainerEnv_InitContainer tests getting env from initContainer
func TestGetContainerEnv_InitContainer(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createEnvTestDeployment("test-deploy", "default", nil, []interface{}{
		map[string]interface{}{
			"name":  "init-db",
			"image": "busybox:1.0",
			"env": []interface{}{
				map[string]interface{}{"name": "INIT_VAR", "value": "init"},
			},
		},
	})

	currentEnv, isInit, err := wh.getContainerEnv(deployment, "init-db")
	require.NoError(t, err)
	assert.True(t, isInit, "should be init container")
	assert.NotNil(t, currentEnv)
	assert.Len(t, currentEnv, 1)
}

// TestGetContainerEnv_NoEnv tests getting env from container without env vars
func TestGetContainerEnv_NoEnv(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createEnvTestDeployment("test-deploy", "default", []interface{}{
		map[string]interface{}{
			"name":  "nginx",
			"image": "nginx:1.20",
			// No env field
		},
	}, nil)

	currentEnv, isInit, err := wh.getContainerEnv(deployment, "nginx")
	require.NoError(t, err)
	assert.False(t, isInit)
	assert.Nil(t, currentEnv, "env should be nil if not defined")
}

// TestGetContainerEnv_ContainerNotFound tests error when container not found
func TestGetContainerEnv_ContainerNotFound(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	deployment := createEnvTestDeployment("test-deploy", "default", []interface{}{
		map[string]interface{}{
			"name":  "nginx",
			"image": "nginx:1.20",
		},
	}, nil)

	_, _, err := wh.getContainerEnv(deployment, "nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "container \"nonexistent\" not found")
}

// TestBuildEnvPatch_RegularContainer tests patch for regular container
func TestBuildEnvPatch_RegularContainer(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	addVars := []*pbv1.EnvVar{
		{Name: "VAR1", Value: "value1"},
	}

	patch := wh.buildEnvPatch("nginx", addVars, nil, false)

	// Verify patch structure
	spec, ok := patch["spec"].(map[string]interface{})
	require.True(t, ok)

	template, ok := spec["template"].(map[string]interface{})
	require.True(t, ok)

	podSpec, ok := template["spec"].(map[string]interface{})
	require.True(t, ok)

	containers, ok := podSpec["containers"].([]interface{})
	require.True(t, ok)
	require.Len(t, containers, 1)

	container := containers[0].(map[string]interface{})
	assert.Equal(t, "nginx", container["name"])

	// Should NOT have initContainers
	_, hasInit := podSpec["initContainers"]
	assert.False(t, hasInit)
}

// TestBuildEnvPatch_InitContainer tests patch for initContainer
func TestBuildEnvPatch_InitContainer(t *testing.T) {
	wh := createTestWorkloadHandler(t)

	addVars := []*pbv1.EnvVar{
		{Name: "INIT_VAR", Value: "init"},
	}

	patch := wh.buildEnvPatch("init-db", addVars, nil, true)

	// Verify patch structure
	spec, ok := patch["spec"].(map[string]interface{})
	require.True(t, ok)

	template, ok := spec["template"].(map[string]interface{})
	require.True(t, ok)

	podSpec, ok := template["spec"].(map[string]interface{})
	require.True(t, ok)

	initContainers, ok := podSpec["initContainers"].([]interface{})
	require.True(t, ok)
	require.Len(t, initContainers, 1)

	container := initContainers[0].(map[string]interface{})
	assert.Equal(t, "init-db", container["name"])

	// Should NOT have regular containers
	_, hasRegular := podSpec["containers"]
	assert.False(t, hasRegular)
}

// TestValidateEnvVarName_Valid tests valid env var names
func TestValidateEnvVarName_Valid(t *testing.T) {
	validNames := []string{
		"MY_VAR",
		"VAR123",
		"_VAR",
		"VAR_NAME_123",
		"A",
		"a_b_c",
		"ENV",
	}

	for _, name := range validNames {
		t.Run(name, func(t *testing.T) {
			err := validateEnvVarName(name)
			assert.NoError(t, err, "name should be valid: %s", name)
		})
	}
}

// TestValidateEnvVarName_Empty tests empty name
func TestValidateEnvVarName_Empty(t *testing.T) {
	err := validateEnvVarName("")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be empty")
}

// TestValidateEnvVarName_StartsWithDigit tests name starting with digit
func TestValidateEnvVarName_StartsWithDigit(t *testing.T) {
	err := validateEnvVarName("9VAR")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not start with digit")
}

// TestValidateEnvVarName_InvalidChars tests invalid characters
func TestValidateEnvVarName_InvalidChars(t *testing.T) {
	invalidNames := []string{
		"VAR-NAME",  // dash
		"VAR NAME",  // space
		"VAR.NAME",  // dot
		"VAR@NAME",  // at
		"VAR$NAME",  // dollar
		"VAR/NAME",  // slash
		"VAR\\NAME", // backslash
		"VAR:NAME",  // colon
		"VAR;NAME",  // semicolon
		"VAR+NAME",  // plus
		"VAR=NAME",  // equals
		"VAR[NAME]", // brackets
		"VAR{NAME}", // braces
		"VAR(NAME)", // parens
	}

	for _, name := range invalidNames {
		t.Run(name, func(t *testing.T) {
			err := validateEnvVarName(name)
			require.Error(t, err, "name should be invalid: %s", name)
			assert.Contains(t, err.Error(), "invalid character")
		})
	}
}

// TestValidateEnvVarName_TooLong tests name exceeding max length
func TestValidateEnvVarName_TooLong(t *testing.T) {
	// Create name longer than 256 chars
	longName := ""
	for i := 0; i < 260; i++ {
		longName += "A"
	}

	err := validateEnvVarName(longName)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too long")
}

// ===================================================================
// Test Helpers
// ===================================================================

// extractEnvFromPatch extracts the env array from a patch
func extractEnvFromPatch(t *testing.T, patch map[string]interface{}, containerType string) []interface{} {
	t.Helper()

	spec := patch["spec"].(map[string]interface{})
	template := spec["template"].(map[string]interface{})
	podSpec := template["spec"].(map[string]interface{})
	containers := podSpec[containerType].([]interface{})
	container := containers[0].(map[string]interface{})

	envArray, ok := container["env"].([]interface{})
	if !ok {
		return nil
	}

	return envArray
}

// createEnvTestDeployment creates a deployment for env tests
func createEnvTestDeployment(
	name, namespace string,
	containers, initContainers []interface{},
) *unstructured.Unstructured {
	podSpec := map[string]interface{}{}

	if containers != nil {
		podSpec["containers"] = containers
	} else {
		// Default nginx container if not specified
		podSpec["containers"] = []interface{}{
			map[string]interface{}{
				"name":  "nginx",
				"image": "nginx:1.20",
			},
		}
	}

	if initContainers != nil {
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

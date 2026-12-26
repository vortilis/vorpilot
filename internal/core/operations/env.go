// Package operations provides SET_ENV operation implementation.
//
// This file implements executeSetEnv - managing container environment variables in workloads
// using Kubernetes strategic merge patch.
//
// Features:
// - Add/update environment variables (direct values)
// - Remove environment variables
// - Support for valueFrom (ConfigMapKeyRef, SecretKeyRef)
// - Bulk env update with selectors (label/field/names)
// - Streaming progress updates (PENDING → IN_PROGRESS → SUCCESS/FAILED)
// - Continue-on-error (one failure doesn't abort entire operation)
// - Support for regular containers and initContainers
// - Support for Deployment, StatefulSet, DaemonSet, ReplicaSet
//
// Strategic merge patch mechanism:
// Uses strategic merge patch to update container env vars:
// - Patch location: spec.template.spec.containers[].env[]
// - Patch type: StrategicMergePatchType
// - Merge by: container name (used as key for matching)
// - Effect: Only env array updated, other container fields preserved
//
// Environment variable types:
// 1. Direct value: env.value = "production"
// 2. ConfigMap reference: env.valueFrom.configMapKeyRef
// 3. Secret reference: env.valueFrom.secretKeyRef
//
// Env var naming rules:
// - Alphanumeric + underscore only
// - Cannot start with digit
// - Case-sensitive (MY_VAR ≠ my_var)
// - Convention: UPPER_SNAKE_CASE
// - Max length: 256 chars (configurable)
//
// Rolling update behavior:
// - Deployment: standard RollingUpdate (creates new ReplicaSet)
// - StatefulSet: ordered rolling update (from last to first)
// - DaemonSet: one pod per node, gradual update
// - ReplicaSet: technically works, but not recommended (use Deployment)
//
// Memory efficiency:
// - A few workloads at a time through runBulk (bulk_runner.go), no accumulation in memory
// - Streaming updates without buffering
// - Client cleanup after operation
package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// executeSetEnv performs SET_ENV operation on workloads.
//
// Parameters:
//   - req: WorkloadActionRequest with env params
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error if operation setup fails
//
// Workflow:
//  1. Validate env params (container_name, env_vars/remove_vars)
//  2. Get target workloads (via selector)
//  3. For each workload:
//     - Send PENDING update
//     - Send IN_PROGRESS update
//     - Execute set env (strategic merge patch)
//     - Send SUCCESS/FAILED update
//  4. Send final JobSummary
//
// Error handling:
// - InvalidArgument: Missing/invalid params or env var names
// - NotFound: No workloads matched selector or container not found
// - Continue-on-error: Individual failures don't abort operation
//
// Env var update:
// - Finds container by name in spec.template.spec.containers or initContainers
// - Applies changes to env array (add/update/remove vars)
// - Creates strategic merge patch with updated env array
// - Kubernetes controller detects template change → initiates rolling update
// - Pods gradually recreated with new env vars
func (wh *WorkloadHandler) executeSetEnv(
	req *pbv1.WorkloadActionRequest,
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
) error {
	ctx := stream.Context()
	startTime := time.Now()

	containerName, envVars, removeVars, err := validateSetEnvRequest(req)
	if err != nil {
		return err
	}

	// The operation's own client and request rate (bulk_runner.go)
	client, cleanup, err := wh.handler.bulkDynamicClient(ctx, req.ClusterId)
	if err != nil {
		wh.logger.TypedErrorf(logpkg.LogTypeKubernetes,
			"Failed to get Kubernetes client for cluster %s: %v", req.ClusterId, err)
		return status.Errorf(codes.Internal, "failed to get kubernetes client: %v", err)
	}
	defer cleanup()

	// Get workload GVR
	gvr, err := wh.getWorkloadGVR(req.WorkloadType)
	if err != nil {
		wh.logger.TypedErrorf(logpkg.LogTypeKubernetes,
			"Invalid workload type: %v", err)
		return status.Errorf(codes.InvalidArgument, "invalid workload type: %v", err)
	}

	// Get target workloads
	workloadNames, err := wh.getTargetWorkloads(ctx, client, req.Namespace, gvr, req)
	if err != nil {
		wh.logger.TypedErrorf(logpkg.LogTypeKubernetes,
			"Failed to get target workloads: %v", err)
		return targetWorkloadsError(err, req.ClusterId)
	}

	total := len(workloadNames)
	if total == 0 {
		return status.Error(codes.NotFound, "no workloads matched selector")
	}

	wh.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"SET_ENV: %d workload(s) matched selector (cluster=%s, namespace=%s, type=%s, container=%s)",
		total, req.ClusterId, req.Namespace, req.WorkloadType, containerName)

	metricsRecorder := wh.newMetricsRecorder(req, "set_env")
	result := wh.runWorkloadMutations(
		ctx, stream, req.ClusterId, workloadNames, metricsRecorder, workloadMutation{
			apply: func(ctx context.Context, name string) (int32, error) {
				return 0, wh.setContainerEnv(ctx, client, req.Namespace, gvr, name,
					containerName, envVars, removeVars)
			},
			failureMessage: "SET_ENV failed for workload",
			failureMetric:  "set_env_failed",
			successLog: func(name string, _ int32) {
				wh.logger.TypedInfof(logpkg.LogTypeKubernetes,
					"SET_ENV succeeded for workload %s/%s (container=%s, added=%d, removed=%d)",
					req.Namespace, name, containerName, len(envVars), len(removeVars))
			},
		})
	if err := bulkInterrupted(ctx, wh.logger, req.ClusterId, "set_env", total,
		result.notStarted, result.stopped); err != nil {
		return err
	}

	return wh.finishSimpleWorkloadMutation(stream, startTime, total, result.successful, result.failed,
		result.failedTargets, metricsRecorder, "SET_ENV operation completed")
}

func validateSetEnvRequest(
	req *pbv1.WorkloadActionRequest,
) (string, []*pbv1.EnvVar, []string, error) {
	params := req.GetEnv()
	if params == nil {
		return "", nil, nil, status.Error(codes.InvalidArgument, "env params required for SET_ENV action")
	}
	if params.ContainerName == "" {
		return "", nil, nil, status.Error(codes.InvalidArgument, "container_name is required")
	}
	if len(params.EnvVars) == 0 && len(params.RemoveVars) == 0 {
		return "", nil, nil, status.Error(codes.InvalidArgument, "at least one env_vars or remove_vars required")
	}
	for _, envVar := range params.EnvVars {
		if err := validateEnvVarName(envVar.Name); err != nil {
			return "", nil, nil, err
		}
	}
	return params.ContainerName, params.EnvVars, params.RemoveVars, nil
}

// setContainerEnv updates environment variables for a container in a workload.
//
// Parameters:
//   - ctx: Context for cancellation
//   - client: Kubernetes dynamic client
//   - namespace: Namespace containing the workload
//   - gvr: GroupVersionResource for the workload type
//   - workloadName: Name of the workload
//   - containerName: Name of the container to update
//   - envVars: Environment variables to add/update
//   - removeVars: Environment variable names to remove
//
// Returns:
//   - error: Error if operation fails
//
// Workflow:
//  1. Get current workload
//  2. Find container and get current env vars
//  3. Apply changes (add, update, remove)
//  4. Build strategic merge patch
//  5. Apply patch to workload
//
// Error cases:
// - Workload not found
// - Container not found
// - Patch creation failed
// - Patch apply failed
func (wh *WorkloadHandler) setContainerEnv(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	gvr schema.GroupVersionResource,
	workloadName string,
	containerName string,
	envVars []*pbv1.EnvVar,
	removeVars []string,
) error {
	// 1. Get current workload
	workload, err := client.Resource(gvr).
		Namespace(namespace).
		Get(ctx, workloadName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("failed to get workload: %w", err)
	}

	// 2. Find container to verify it exists and determine if it's an initContainer
	_, isInitContainer, err := wh.getContainerEnv(workload, containerName)
	if err != nil {
		return err // Container not found
	}

	// 3. Prepare strategic merge patch with add/update and delete operations
	patch := wh.buildEnvPatch(containerName, envVars, removeVars, isInitContainer)

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("failed to marshal patch: %w", err)
	}

	// 4. Apply strategic merge patch
	_, err = client.Resource(gvr).
		Namespace(namespace).
		Patch(ctx, workloadName, types.StrategicMergePatchType,
			patchBytes, metav1.PatchOptions{FieldManager: ActionFieldManager})
	if err != nil {
		return fmt.Errorf("failed to patch workload: %w", err)
	}

	wh.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Environment variables updated for container %s in %s/%s (added=%d, removed=%d)",
		containerName, namespace, workloadName, len(envVars), len(removeVars))

	return nil
}

// getContainerEnv retrieves current environment variables for a container.
//
// Parameters:
//   - workload: Unstructured workload object
//   - containerName: Name of container to find
//
// Returns:
//   - currentEnv: Current env var array (may be nil if no env vars)
//   - isInitContainer: True if container is an initContainer
//   - error: Error if container not found
//
// Searches:
//  1. spec.template.spec.containers[] (regular containers)
//  2. spec.template.spec.initContainers[] (init containers)
//
// Returns nil env array if container exists but has no env vars defined.
func (wh *WorkloadHandler) getContainerEnv(
	workload *unstructured.Unstructured,
	containerName string,
) (currentEnv []interface{}, isInitContainer bool, err error) {
	spec, found, err := unstructured.NestedMap(
		workload.Object, "spec", "template", "spec")
	if err != nil || !found {
		return nil, false, fmt.Errorf("failed to get pod template spec: %w", err)
	}

	if container, ok := findContainerMap(spec, "containers", containerName); ok {
		env, _, _ := unstructured.NestedSlice(container, "env")
		return env, false, nil
	}
	if container, ok := findContainerMap(spec, "initContainers", containerName); ok {
		env, _, _ := unstructured.NestedSlice(container, "env")
		return env, true, nil
	}

	return nil, false, fmt.Errorf("container %q not found in workload", containerName)
}

// buildEnvPatch creates a strategic merge patch for environment variables
// using $patch directive to support env var removal.
//
// Parameters:
//   - containerName: Name of container to patch
//   - addVars: Env vars to add or update
//   - removeVars: Env var names to remove
//   - isInitContainer: True if container is an initContainer
//
// Returns:
//   - map[string]interface{}: Patch object
//
// Patch structure:
//
//	{
//	  "spec": {
//	    "template": {
//	      "spec": {
//	        "containers": [{
//	          "name": "...",
//	          "env": [
//	            {"name": "NEW", "value": "new-value"},     // Add/update
//	            {"name": "OLD", "$patch": "delete"}         // Remove
//	          ]
//	        }]
//	      }
//	    }
//	  }
//	}
//
// The $patch: delete directive removes env vars from the array.
// This is the correct way to delete elements from arrays in Strategic Merge Patch.
//
// NOTE: $setElementOrder does NOT work for deletion, only for ordering!
func (wh *WorkloadHandler) buildEnvPatch(
	containerName string,
	addVars []*pbv1.EnvVar,
	removeVars []string,
	isInitContainer bool,
) map[string]interface{} {
	containerPath := "containers"
	if isInitContainer {
		containerPath = "initContainers"
	}

	// Build env array with add/update and delete operations
	envArray := make([]interface{}, 0, len(addVars)+len(removeVars))

	// Add vars for add/update operations
	for _, envVar := range addVars {
		newEnv := map[string]interface{}{
			"name": envVar.Name,
		}

		// Determine value source
		switch {
		case envVar.GetConfigMapRef() != nil:
			cmRef := envVar.GetConfigMapRef()
			newEnv["valueFrom"] = map[string]interface{}{
				"configMapKeyRef": map[string]interface{}{
					"name": cmRef.Name,
					"key":  cmRef.Key,
				},
			}
		case envVar.GetSecretRef() != nil:
			secretRef := envVar.GetSecretRef()
			newEnv["valueFrom"] = map[string]interface{}{
				"secretKeyRef": map[string]interface{}{
					"name": secretRef.Name,
					"key":  secretRef.Key,
				},
			}
		default:
			newEnv["value"] = envVar.Value
		}

		envArray = append(envArray, newEnv)
	}

	// Add vars for delete operations with $patch: delete directive
	for _, removeVar := range removeVars {
		deleteEnv := map[string]interface{}{
			"name":   removeVar,
			"$patch": "delete",
		}
		envArray = append(envArray, deleteEnv)
	}

	container := map[string]interface{}{
		"name": containerName,
	}

	// Only add env array if there are operations
	if len(envArray) > 0 {
		container["env"] = envArray
	}

	return map[string]interface{}{
		"spec": map[string]interface{}{
			"template": map[string]interface{}{
				"spec": map[string]interface{}{
					containerPath: []interface{}{container},
				},
			},
		},
	}
}

// validateEnvVarName validates environment variable name.
//
// Parameters:
//   - name: Env var name to validate
//
// Returns:
//   - error: InvalidArgument error if name is invalid
//
// Kubernetes env var naming rules:
// - Alphanumeric + underscore only
// - Must not start with digit
// - Case-sensitive
// - Max length: 256 chars (configurable)
//
// Valid examples: MY_VAR, VAR123, _VAR
// Invalid examples: 9VAR, VAR-NAME, VAR NAME, ""
func validateEnvVarName(name string) error {
	if name == "" {
		return status.Error(codes.InvalidArgument, "env var name cannot be empty")
	}

	// Max length check
	const maxEnvVarNameLength = 256
	if len(name) > maxEnvVarNameLength {
		return status.Errorf(codes.InvalidArgument,
			"env var name too long (max %d chars): %s", maxEnvVarNameLength, name)
	}

	// Check first character (must not be digit)
	if name[0] >= '0' && name[0] <= '9' {
		return status.Errorf(codes.InvalidArgument,
			"env var name must not start with digit: %s", name)
	}

	// Check allowed characters (alphanumeric + underscore)
	for i, ch := range name {
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		isUnderscore := ch == '_'

		if !isAlpha && !isDigit && !isUnderscore {
			return status.Errorf(codes.InvalidArgument,
				"env var name contains invalid character at position %d: %s", i, name)
		}
	}

	return nil
}

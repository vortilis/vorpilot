// Package operations provides SET_IMAGE operation implementation.
//
// This file implements executeSetImage - updating container images in workloads using
// Kubernetes strategic merge patch.
//
// Features:
// - Bulk image update with selectors (label/field/names)
// - Streaming progress updates (PENDING → IN_PROGRESS → SUCCESS/FAILED)
// - Continue-on-error (one failure doesn't abort entire operation)
// - Support for regular containers and initContainers
// - Support for Deployment, StatefulSet, DaemonSet, ReplicaSet
//
// Strategic merge patch mechanism:
// Uses strategic merge patch to update container image:
// - Patch location: spec.template.spec.containers[].image
// - Patch type: StrategicMergePatchType
// - Merge by: container name (used as key for matching)
// - Effect: Only image field updated, other container fields preserved
//
// Image format support:
// - Tag-based: nginx:1.21, nginx:latest
// - Digest-based: nginx@sha256:abc123... (immutable)
// - With registry: gcr.io/project/app:v1.0.0
// - Private registries: my-registry.com:5000/app:tag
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
	"strings"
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

// executeSetImage performs SET_IMAGE operation on workloads.
//
// Parameters:
//   - req: WorkloadActionRequest with image params
//   - stream: Server stream for sending progress updates
//
// Returns:
//   - error: gRPC error if operation setup fails
//
// Workflow:
//  1. Validate image params (container_name, image)
//  2. Get target workloads (via selector)
//  3. For each workload:
//     - Send PENDING update
//     - Send IN_PROGRESS update
//     - Execute set image (strategic merge patch)
//     - Send SUCCESS/FAILED update
//  4. Send final JobSummary
//
// Error handling:
// - InvalidArgument: Missing/invalid params or image format
// - NotFound: No workloads matched selector or container not found
// - Continue-on-error: Individual failures don't abort operation
//
// Image update:
// - Finds container by name in spec.template.spec.containers or initContainers
// - Creates strategic merge patch with new image
// - Kubernetes controller detects template change → initiates rolling update
// - Pods gradually recreated with new image
func (wh *WorkloadHandler) executeSetImage(
	req *pbv1.WorkloadActionRequest,
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
) error {
	ctx := stream.Context()
	startTime := time.Now()

	// Validate image params
	if req.GetImage() == nil {
		return status.Error(codes.InvalidArgument, "image params required for SET_IMAGE action")
	}

	containerName := req.GetImage().ContainerName
	newImage := req.GetImage().Image

	if containerName == "" {
		return status.Error(codes.InvalidArgument, "container_name is required")
	}

	if newImage == "" {
		return status.Error(codes.InvalidArgument, "image is required")
	}

	// Validate image format
	if err := validateImageFormat(newImage); err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid image format: %v", err)
	}

	wh.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":     req.ClusterId,
		"namespace":      req.Namespace,
		"workload_type":  req.WorkloadType.String(),
		"container_name": containerName,
		"new_image":      newImage,
	}).Info("Starting SET_IMAGE operation")

	// Get GVR for workload type
	gvr, err := wh.getWorkloadGVR(req.WorkloadType)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid workload type: %v", err)
	}

	// The operation's own client and request rate (bulk_runner.go)
	dynamicClient, cleanup, err := wh.handler.bulkDynamicClient(ctx, req.ClusterId)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get kubernetes client: %v", err)
	}
	defer cleanup()

	// Get list of target workloads
	workloadNames, err := wh.getTargetWorkloads(ctx, dynamicClient, req.Namespace, gvr, req)
	if err != nil {
		return targetWorkloadsError(err, req.ClusterId)
	}

	totalTargets := len(workloadNames)
	if totalTargets == 0 {
		return status.Error(codes.NotFound, "no workloads matched selector")
	}

	wh.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Found %d workload(s) to update image", totalTargets)

	metricsRecorder := wh.newMetricsRecorder(req, "set_image")
	result := wh.runWorkloadMutations(
		ctx, stream, req.ClusterId, workloadNames, metricsRecorder, workloadMutation{
			apply: func(ctx context.Context, name string) (int32, error) {
				return 0, wh.setContainerImage(ctx, dynamicClient, req.Namespace, gvr, name, containerName, newImage)
			},
			failureMessage: "Failed to set container image",
			failureMetric:  "set_image_failed",
			successLog: func(name string, _ int32) {
				wh.logger.TypedInfof(logpkg.LogTypeKubernetes,
					"Successfully updated image for workload: %s/%s", req.Namespace, name)
			},
		})
	if err := bulkInterrupted(ctx, wh.logger, req.ClusterId, "set_image", totalTargets,
		result.notStarted, result.stopped); err != nil {
		return err
	}

	return wh.finishSetImage(stream, startTime, totalTargets, result.successful, result.failed,
		result.failedTargets, metricsRecorder)
}

func (wh *WorkloadHandler) finishSetImage(
	stream pbv1.ActionService_ExecuteWorkloadActionServer,
	startTime time.Time,
	totalTargets, successful, failed int,
	failedTargets []string,
	metricsRecorder *workloadMetricsRecorder,
) error {
	return wh.finishSimpleWorkloadMutation(stream, startTime, totalTargets, successful, failed,
		failedTargets, metricsRecorder, "SET_IMAGE operation completed")
}

// setContainerImage updates container image in a workload using strategic merge patch.
//
// Parameters:
//   - ctx: Context for the operation
//   - client: Dynamic Kubernetes client
//   - namespace: Namespace of the workload
//   - gvr: GroupVersionResource for the workload
//   - workloadName: Name of the workload
//   - containerName: Name of the container to update
//   - newImage: New image to set (e.g., "nginx:1.21")
//
// Returns:
//   - error: Error if image update fails
//
// Implementation:
// - Gets current workload to verify container exists
// - Finds container in spec.template.spec.containers or initContainers
// - Creates strategic merge patch with new image
// - Applies patch using StrategicMergePatchType
//
// Strategic merge patch:
// - Merges by container name (name field is the key)
// - Only updates image field, preserves other container fields
// - Kubernetes API handles merging logic
//
// Effect:
// - Kubernetes controller detects template change
// - Initiates rolling update (creates new ReplicaSet for Deployment)
// - Pods gradually recreated with new image
// - Image pull policy (Always/IfNotPresent/Never) is respected
func (wh *WorkloadHandler) setContainerImage(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	gvr schema.GroupVersionResource,
	workloadName string,
	containerName string,
	newImage string,
) error {
	// Get current workload to verify container exists
	workload, err := client.Resource(gvr).Namespace(namespace).Get(ctx, workloadName, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("failed to get workload: %w", err)
	}

	// Find container and determine if it's an init container
	isInitContainer, err := wh.findContainer(workload, containerName)
	if err != nil {
		return err // Container not found
	}

	// Prepare strategic merge patch
	var patch map[string]interface{}

	if isInitContainer {
		// Patch initContainers
		patch = map[string]interface{}{
			"spec": map[string]interface{}{
				"template": map[string]interface{}{
					"spec": map[string]interface{}{
						"initContainers": []interface{}{
							map[string]interface{}{
								"name":  containerName,
								"image": newImage,
							},
						},
					},
				},
			},
		}
	} else {
		// Patch regular containers
		patch = map[string]interface{}{
			"spec": map[string]interface{}{
				"template": map[string]interface{}{
					"spec": map[string]interface{}{
						"containers": []interface{}{
							map[string]interface{}{
								"name":  containerName,
								"image": newImage,
							},
						},
					},
				},
			},
		}
	}

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("failed to marshal patch: %w", err)
	}

	// Apply strategic merge patch
	_, err = client.Resource(gvr).Namespace(namespace).Patch(
		ctx,
		workloadName,
		types.StrategicMergePatchType,
		patchBytes,
		metav1.PatchOptions{FieldManager: ActionFieldManager},
	)
	if err != nil {
		return fmt.Errorf("failed to patch workload: %w", err)
	}

	wh.logger.TypedInfof(logpkg.LogTypeKubernetes,
		"Container %s in %s/%s updated to image %s",
		containerName, namespace, workloadName, newImage)

	return nil
}

// findContainer finds a container by name in workload and determines its type.
//
// Parameters:
//   - workload: Unstructured workload object
//   - containerName: Name of the container to find
//
// Returns:
//   - isInitContainer: True if container is an initContainer, false if regular container
//   - error: Error if container not found
//
// Search order:
//  1. Check spec.template.spec.containers
//  2. If not found, check spec.template.spec.initContainers
//  3. If still not found, return error
//
// Init containers:
// - Execute before regular containers
// - Must complete successfully before pod starts
// - Often used for setup tasks (e.g., database migration)
func (wh *WorkloadHandler) findContainer(
	workload *unstructured.Unstructured,
	containerName string,
) (isInitContainer bool, err error) {
	// Parse spec.template.spec
	spec, found, err := unstructured.NestedMap(workload.Object, "spec", "template", "spec")
	if err != nil || !found {
		return false, fmt.Errorf("failed to get pod template spec")
	}

	if _, ok := findContainerMap(spec, "containers", containerName); ok {
		return false, nil
	}
	if _, ok := findContainerMap(spec, "initContainers", containerName); ok {
		return true, nil
	}

	// Container not found
	return false, fmt.Errorf(
		"container %q not found in workload (checked containers and initContainers)",
		containerName)
}

func findContainerMap(spec map[string]interface{}, field, containerName string) (map[string]interface{}, bool) {
	containers, found, err := unstructured.NestedSlice(spec, field)
	if err != nil || !found {
		return nil, false
	}
	for _, container := range containers {
		containerMap, ok := container.(map[string]interface{})
		if !ok {
			continue
		}
		name, ok := containerMap["name"].(string)
		if ok && name == containerName {
			return containerMap, true
		}
	}
	return nil, false
}

// validateImageFormat validates image format.
//
// Parameters:
//   - image: Image string to validate
//
// Returns:
//   - error: Validation error or nil if valid
//
// Supported formats:
//   - Tag-based: nginx:1.21, nginx:latest
//   - Digest-based: nginx@sha256:abc123...
//   - With registry: gcr.io/project/app:v1.0.0
//   - Private registries: my-registry.com:5000/app:tag
//   - Without tag: nginx (K8s will use :latest)
//
// Validation rules:
// - Must not be empty (checked by caller)
// - Must not contain spaces
// - Basic format validation (detailed validation by K8s API)
//
// Note: Kubernetes API performs detailed validation, so we only check
// basic format issues that would definitely fail.
func validateImageFormat(image string) error {
	// Check for spaces (invalid in image reference)
	if strings.Contains(image, " ") {
		return fmt.Errorf("image must not contain spaces")
	}

	// Allow empty tag (K8s will use :latest)
	// Allow all valid image formats:
	// - name:tag
	// - name@digest
	// - registry/name:tag
	// - registry:port/name:tag

	// Additional validation is handled by Kubernetes API
	// If image is invalid, K8s will reject the patch

	return nil
}

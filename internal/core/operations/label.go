// Package operations provides LABEL operation implementation for bulk label management.
//
// LABEL operation supports three types of selectors:
// - Label selector: "app=nginx,tier=backend"
// - Field selector: "status.phase=Running"
// - Resource names: List of specific resource names
//
// Label operations:
// - Add labels: Create new labels or update existing ones
// - Remove labels: Delete specified labels from resources
// - Combined: Add and remove labels in a single operation
//
// Features:
// - Streaming progress updates (PENDING → IN_PROGRESS → SUCCESS/FAILED)
// - JSON Patch for atomic updates (RFC 6902)
// - Optimistic locking with resourceVersion
// - Retry logic on conflicts (exponential backoff)
// - Continue-on-error: Failed updates don't abort the operation
// - Label validation (Kubernetes constraints)
// - Detailed error reporting per resource
// - JSON Pointer escaping for special characters (RFC 6901)
//
// Memory efficiency:
// - Processes resources one by one without buffering all in memory
// - Releases Kubernetes client after operation
// - Suitable for bulk operations with 1000+ resources
//
// Label validation rules (Kubernetes constraints):
// - Label name: max 63 chars, alphanumeric + '-', '_', '.'
// - Label prefix: max 253 chars, DNS subdomain format (optional)
// - Label value: max 63 chars, alphanumeric + '-', '_', '.'
// - Reserved prefixes: kubernetes.io/, k8s.io/ (warning only)
package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	// MaxLabelNameLength is the maximum length for label name (without prefix).
	MaxLabelNameLength = 63

	// MaxLabelPrefixLength is the maximum length for label prefix.
	MaxLabelPrefixLength = 253

	// MaxLabelValueLength is the maximum length for label value.
	MaxLabelValueLength = 63

	// MaxRetries is the maximum number of retry attempts for conflict errors.
	MaxRetries = 5

	// InitialBackoff is the initial backoff duration for retries.
	InitialBackoff = 100 * time.Millisecond
)

var (
	// labelNameRegex validates label name (alphanumeric + '-', '_', '.').
	// Must start and end with alphanumeric character.
	labelNameRegex = regexp.MustCompile(`^[a-z0-9A-Z]([-_.a-z0-9A-Z]*[a-z0-9A-Z])?$`)

	// labelPrefixRegex validates DNS subdomain for label prefix.
	labelPrefixRegex = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

	// reservedPrefixes contains Kubernetes reserved label prefixes.
	reservedPrefixes = []string{"kubernetes.io/", "k8s.io/"}
)

// ExecuteBulkLabel performs bulk label operations on Kubernetes resources with streaming progress.
//
// Parameters:
//   - ctx: Context for the operation (supports cancellation)
//   - req: Label request with cluster ID, namespace, resource type, and selector
//   - stream: gRPC stream for sending progress updates
//
// Returns:
//   - error: Error only if critical failure prevents operation start
//
// Selector types:
// - LabelSelector: Kubernetes label selector (e.g., "app=nginx,tier=backend")
// - FieldSelector: Kubernetes field selector (e.g., "status.phase=Running")
// - Names: List of specific resource names
//
// Label operations:
// - Add/Update: Labels from LabelParams.labels map
// - Remove: Label keys from LabelParams.remove_labels list
// - Combined: Both operations can be performed simultaneously
//
// Progress updates:
//   - PENDING: Resource identified and queued for labeling
//   - IN_PROGRESS: Patch request sent to Kubernetes API
//   - SUCCESS: Labels successfully updated
//   - FAILED: Update failed with error message
//
// Final summary includes:
//   - Total targets
//   - Successful updates
//   - Failed updates
//   - List of failed resource names
//   - Operation duration
//
// Error handling:
// - Continue-on-error: Failed updates don't abort the operation
// - Retry on conflict (resourceVersion mismatch) with exponential backoff
// - Each resource gets individual status update
// - Final summary shows overall success rate
//
// Memory efficiency:
// - Processes resources sequentially without buffering all in memory
// - Immediately sends progress updates (no accumulation)
// - Suitable for updating 1000+ resources
//
// Validation:
// - Empty labels and empty remove_labels returns validation error
// - Invalid label names/values return validation error
// - Reserved prefixes (kubernetes.io/*, k8s.io/*) logged as warning
func (h *OperationHandler) ExecuteBulkLabel(
	ctx context.Context,
	req *pbv1.BulkActionRequest,
	stream BulkActionStream,
) error {
	startTime := time.Now()

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"namespace":     req.Namespace,
		"resource_type": req.ResourceType,
	}).Info("Starting bulk label operation")

	if err := h.validateBulkLabelRequest(req); err != nil {
		return err
	}

	// Parse GVR using the unified ClusterManager.ParseGVR
	gvr, err := h.clusterManager.ParseGVRContext(ctx, req.ClusterId, req.ResourceType)
	if err != nil {
		return fmt.Errorf("failed to parse resource type %q: %w", req.ResourceType, err)
	}

	// The operation's own client and request rate (bulk_runner.go)
	client, cleanup, err := h.bulkDynamicClient(ctx, req.ClusterId)
	if err != nil {
		return fmt.Errorf("failed to get Kubernetes client: %w", err)
	}
	defer cleanup()

	// Get list of target resources
	targets, err := h.getTargetResourcesForLabel(ctx, client, gvr, req)
	if err != nil {
		return fmt.Errorf("failed to get target resources: %w", err)
	}

	if len(targets.names) == 0 {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id":    req.ClusterId,
			"resource_type": req.ResourceType,
		}).Warn("No resources found matching selector")

		// Send empty summary
		ps := NewProgressStreamer(stream, h.logger)
		return ps.SendJobSummary(0, 0, 0, startTime, nil)
	}

	ps := NewProgressStreamer(stream, h.logger)
	successful, failed, failedTargets, notStarted, stopped := h.labelResources(ctx, client, gvr, req, ps, targets)
	if err := bulkInterrupted(ctx, h.logger, req.ClusterId, "label", len(targets.names), notStarted, stopped); err != nil {
		return err
	}
	totalTargets := int32(len(targets.names))

	// Send job summary
	if err := ps.SendJobSummary(totalTargets, successful, failed, startTime, failedTargets); err != nil {
		return fmt.Errorf("failed to send job summary: %w", err)
	}

	duration := time.Since(startTime)
	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"resource_type": req.ResourceType,
		"total":         totalTargets,
		"successful":    successful,
		"failed":        failed,
		"duration_ms":   duration.Milliseconds(),
	}).Info("Completed bulk label operation")

	return nil
}

func (h *OperationHandler) validateBulkLabelRequest(req *pbv1.BulkActionRequest) error {
	if req.LabelParams == nil {
		return fmt.Errorf("label_params is required for LABEL operation")
	}
	if len(req.LabelParams.Labels) == 0 && len(req.LabelParams.RemoveLabels) == 0 {
		return fmt.Errorf("at least one of labels or remove_labels must be specified")
	}
	if err := h.validateLabels(req.LabelParams.Labels); err != nil {
		return fmt.Errorf("invalid labels: %w", err)
	}
	if err := h.validateRemoveLabels(req.LabelParams.RemoveLabels); err != nil {
		return fmt.Errorf("invalid remove_labels: %w", err)
	}
	return nil
}

// labelResources labels every target through runBulk, streaming each one's
// PENDING and IN_PROGRESS as it starts and its SUCCESS or FAILED as it ends.
// A target given by name is read when its turn comes, so a missing or
// unreadable one fails on its own; notStarted are the targets left untouched
// by a cancelled caller or by stopped, the cluster failure that ended the
// operation (clusterFailure).
func (h *OperationHandler) labelResources(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	req *pbv1.BulkActionRequest,
	progress *ProgressStreamer,
	targets labelTargets,
) (successful, failed int32, failedTargets []string, notStarted int, stopped error) {
	notStarted, stopped = runBulk(ctx, targets.names, h.bulk.workerCount(),
		func(ctx context.Context, resourceName string) (struct{}, error) {
			resource, listed := targets.listed[resourceName]
			if !listed {
				fetched, err := h.refetchResource(ctx, client, gvr, req.Namespace, resourceName)
				if err != nil {
					return struct{}{}, err
				}
				resource = *fetched
			}
			return struct{}{}, h.labelResourceWithRetry(ctx, client, gvr, req.Namespace, resource, req.LabelParams)
		},
		bulkHooks[struct{}]{
			stops: func(err error) bool { return clusterFailure(err, req.ClusterId) },
			begin: func(resourceName string) {
				h.sendLabelStatus(progress, resourceName, pbv1.TargetStatusUpdate_PENDING, "")
				h.sendLabelStatus(progress, resourceName, pbv1.TargetStatusUpdate_IN_PROGRESS, "")
			},
			end: func(resourceName string, _ struct{}, err error) {
				if err != nil {
					failed++
					failedTargets = append(failedTargets, resourceName)
					h.sendLabelStatus(progress, resourceName, pbv1.TargetStatusUpdate_FAILED, err.Error())
					h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
						"resource_name": resourceName,
						"error":         err.Error(),
					}).Error("Failed to label resource")
					return
				}
				successful++
				h.sendLabelStatus(progress, resourceName, pbv1.TargetStatusUpdate_SUCCESS, "")
			},
		})
	return successful, failed, failedTargets, notStarted, stopped
}

// sendLabelStatus sends one target's status and logs a failed send: a dropped
// progress update must not fail the target it reports.
func (h *OperationHandler) sendLabelStatus(
	progress *ProgressStreamer,
	resourceName string,
	st pbv1.TargetStatusUpdate_Status,
	errorMsg string,
) {
	if err := progress.SendTargetStatus(resourceName, st, errorMsg); err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"resource_name": resourceName,
			"status":        st.String(),
			"error":         err.Error(),
		}).Warn("Failed to send target status, continuing")
	}
}

// labelResourceWithRetry performs label operation on a resource with retry logic.
func (h *OperationHandler) labelResourceWithRetry(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	namespace string,
	resource unstructured.Unstructured,
	params *pbv1.LabelParams,
) error {
	var lastErr error
	backoff := InitialBackoff

	for attempt := 0; attempt < MaxRetries; attempt++ {
		if attempt > 0 {
			// Exponential backoff; a cancelled caller does not wait it out
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
			backoff *= 2

			h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
				"resource_name": resource.GetName(),
				"attempt":       attempt + 1,
				"backoff_ms":    backoff.Milliseconds(),
			}).Debug("Retrying label operation")
		}

		// Perform label operation
		err := h.labelResource(ctx, client, gvr, namespace, resource, params)
		if err == nil {
			return nil
		}

		lastErr = err

		// Check if error is retryable (conflict)
		if !strings.Contains(err.Error(), "conflict") {
			// Non-retryable error
			return err
		}

		// Conflict error - refetch and retry
		refetched, refetchErr := h.refetchResource(ctx, client, gvr, namespace, resource.GetName())
		if refetchErr != nil {
			return fmt.Errorf("failed to refetch resource after conflict: %w", refetchErr)
		}
		resource = *refetched
	}

	return fmt.Errorf("max retries exceeded: %w", lastErr)
}

// labelResource performs label operation on a single resource using JSON Patch.
//
// JSON Patch approach:
// - Add/Update labels: {"op": "add", "path": "/metadata/labels/key", "value": "val"}
// - Remove labels: {"op": "remove", "path": "/metadata/labels/key"}
//
// Why JSON Patch instead of Merge Patch:
// - Merge Patch cannot reliably remove labels (requires null values)
// - JSON Patch explicitly supports "remove" operation
// - Works with all resource types (including CRDs)
// - Atomic operation with proper semantics
func (h *OperationHandler) labelResource(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	namespace string,
	resource unstructured.Unstructured,
	params *pbv1.LabelParams,
) error {
	resourceName := resource.GetName()

	// Build JSON Patch operations
	var patchOps []map[string]any

	// Ensure /metadata/labels path exists if adding labels
	if len(params.Labels) > 0 {
		currentLabels := resource.GetLabels()
		if currentLabels == nil {
			// Create labels map if it doesn't exist
			patchOps = append(patchOps, map[string]any{
				"op":    "add",
				"path":  "/metadata/labels",
				"value": map[string]string{},
			})
		}
	}

	// Add/Update labels operations
	for key, value := range params.Labels {
		patchOps = append(patchOps, map[string]any{
			"op":    "add",
			"path":  "/metadata/labels/" + escapeJSONPointer(key),
			"value": value,
		})
	}

	// Remove labels operations
	for _, key := range params.RemoveLabels {
		// Check if label exists before trying to remove
		currentLabels := resource.GetLabels()
		if currentLabels != nil {
			if _, exists := currentLabels[key]; exists {
				patchOps = append(patchOps, map[string]any{
					"op":   "remove",
					"path": "/metadata/labels/" + escapeJSONPointer(key),
				})
			}
		}
	}

	// Skip patch if no operations
	if len(patchOps) == 0 {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"resource_name": resourceName,
		}).Debug("No label changes to apply")
		return nil
	}

	// Marshal patch operations
	patchBytes, err := json.Marshal(patchOps)
	if err != nil {
		return fmt.Errorf("failed to marshal JSON patch: %w", err)
	}

	// Apply patch
	var resourceInterface dynamic.ResourceInterface
	if namespace != "" {
		resourceInterface = client.Resource(gvr).Namespace(namespace)
	} else {
		resourceInterface = client.Resource(gvr)
	}

	_, err = resourceInterface.Patch(
		ctx,
		resourceName,
		types.JSONPatchType,
		patchBytes,
		metav1.PatchOptions{FieldManager: ActionFieldManager},
	)
	if err != nil {
		return fmt.Errorf("failed to patch resource: %w", err)
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"resource_name": resourceName,
		"added":         len(params.Labels),
		"removed":       len(params.RemoveLabels),
	}).Debug("Successfully labeled resource")

	return nil
}

// escapeJSONPointer escapes a string for use in JSON Pointer (RFC 6901).
//
// JSON Pointer escaping rules:
// - '~' must be escaped as '~0'
// - '/' must be escaped as '~1'
//
// Example:
// - "app/version" → "app~1version"
// - "foo~bar" → "foo~0bar"
func escapeJSONPointer(s string) string {
	// Order matters: escape '~' first, then '/'
	s = strings.ReplaceAll(s, "~", "~0")
	s = strings.ReplaceAll(s, "/", "~1")
	return s
}

// refetchResource refetches a resource from Kubernetes API to get latest resourceVersion.
func (h *OperationHandler) refetchResource(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	namespace string,
	name string,
) (*unstructured.Unstructured, error) {
	var resourceInterface dynamic.ResourceInterface
	if namespace != "" {
		resourceInterface = client.Resource(gvr).Namespace(namespace)
	} else {
		resourceInterface = client.Resource(gvr)
	}

	resource, err := resourceInterface.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get resource: %w", err)
	}

	return resource, nil
}

// labelTargets are a bulk label's targets: their names in order, and the
// objects a selector's List already returned. A label patch is built from the
// current labels, so a target given by name is read when its turn comes
// (labelResources), never all of them before the first one starts.
type labelTargets struct {
	names  []string
	listed map[string]unstructured.Unstructured
}

// getTargetResourcesForLabel returns the targets to label based on selector.
// This is different from delete.go getTargetResources which returns only resource names.
func (h *OperationHandler) getTargetResourcesForLabel(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	req *pbv1.BulkActionRequest,
) (labelTargets, error) {
	var items []unstructured.Unstructured
	var err error
	switch selector := req.TargetSelector.(type) {
	case *pbv1.BulkActionRequest_LabelSelector:
		items, err = h.ListResources(ctx, client, gvr, req.Namespace, selector.LabelSelector, "")

	case *pbv1.BulkActionRequest_FieldSelector:
		items, err = h.ListResources(ctx, client, gvr, req.Namespace, "", selector.FieldSelector)

	case *pbv1.BulkActionRequest_Names:
		return labelTargets{names: selector.Names.Names}, nil

	default:
		return labelTargets{}, fmt.Errorf("target_selector is required")
	}
	if err != nil {
		return labelTargets{}, err
	}
	targets := labelTargets{
		names:  make([]string, len(items)),
		listed: make(map[string]unstructured.Unstructured, len(items)),
	}
	for i := range items {
		name := items[i].GetName()
		targets.names[i] = name
		targets.listed[name] = items[i]
	}
	return targets, nil
}

// validateLabels validates label keys and values according to Kubernetes constraints.
func (h *OperationHandler) validateLabels(labels map[string]string) error {
	for key, value := range labels {
		if err := h.validateLabelKey(key); err != nil {
			return fmt.Errorf("invalid label key %q: %w", key, err)
		}

		if err := h.validateLabelValue(value); err != nil {
			return fmt.Errorf("invalid label value for key %q: %w", key, err)
		}

		// Check for reserved prefixes (warning only)
		for _, prefix := range reservedPrefixes {
			if strings.HasPrefix(key, prefix) {
				h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
					"label_key": key,
					"prefix":    prefix,
				}).Warn("Using reserved label prefix")
				break
			}
		}
	}

	return nil
}

// validateRemoveLabels validates label keys to remove.
func (h *OperationHandler) validateRemoveLabels(removeLabels []string) error {
	for _, key := range removeLabels {
		if err := h.validateLabelKey(key); err != nil {
			return fmt.Errorf("invalid label key %q: %w", key, err)
		}
	}
	return nil
}

// validateLabelKey validates a single label key.
func (h *OperationHandler) validateLabelKey(key string) error {
	if key == "" {
		return fmt.Errorf("label key cannot be empty")
	}

	// Check for prefix
	parts := strings.SplitN(key, "/", 2)
	if len(parts) != 2 {
		if len(key) > MaxLabelNameLength {
			return fmt.Errorf("label name too long: %d > %d", len(key), MaxLabelNameLength)
		}
		if !labelNameRegex.MatchString(key) {
			return fmt.Errorf("invalid label name format")
		}
		return nil
	}
	prefix, name := parts[0], parts[1]
	if len(prefix) > MaxLabelPrefixLength {
		return fmt.Errorf("label prefix too long: %d > %d", len(prefix), MaxLabelPrefixLength)
	}
	if !labelPrefixRegex.MatchString(prefix) {
		return fmt.Errorf("invalid label prefix format: must be DNS subdomain")
	}
	if len(name) > MaxLabelNameLength {
		return fmt.Errorf("label name too long: %d > %d", len(name), MaxLabelNameLength)
	}
	if !labelNameRegex.MatchString(name) {
		return fmt.Errorf("invalid label name format")
	}
	return nil
}

// validateLabelValue validates a single label value.
func (h *OperationHandler) validateLabelValue(value string) error {
	if len(value) > MaxLabelValueLength {
		return fmt.Errorf("label value too long: %d > %d", len(value), MaxLabelValueLength)
	}

	// Empty value is allowed
	if value == "" {
		return nil
	}

	if !labelNameRegex.MatchString(value) {
		return fmt.Errorf("invalid label value format")
	}

	return nil
}

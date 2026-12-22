// Package operations provides implementations for ActionService operations.
//
// This package contains handlers for imperative and declarative Kubernetes
// operations:
// - DELETE: Bulk resource deletion with streaming progress
// - LABEL: Bulk label operations (add/update/remove)
// - GET_MANIFEST: Retrieve resource manifests in YAML/JSON
// - APPLY: Apply manifests using Server-Side Apply
//
// All bulk operations provide real-time streaming updates to clients,
// allowing them to monitor progress of long-running operations.
//
// Memory efficiency considerations:
// - Streaming progress without accumulating all updates in memory
// - Efficient handling of large resource lists (1000+ resources)
// - Proper cleanup of Kubernetes clients after operations
//
// Error handling:
// - Continue-on-error approach for bulk operations
// - Detailed error reporting per resource
// - Graceful degradation
package operations

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// OperationHandler provides base functionality for all ActionService operations.
// It handles dependency injection and provides common helper methods.
type OperationHandler struct {
	clientPool     *kubernetes.ClientPool
	clusterManager *kubernetes.ClusterManager
	fieldManager   string
	logger         *logpkg.Logger
	// Wait for a CRD applied earlier in the same manifest (apply_crd.go); zero
	// means the Default* constant there.
	crdEstablishTimeout      time.Duration
	crdEstablishPollInterval time.Duration
	// Concurrency and request rate of one bulk operation (bulk_runner.go); a
	// zero field means its default.
	bulk bulkLimits
}

// NewOperationHandler creates a new handler for ActionService operations.
//
// Parameters:
//   - clientPool: Pool of Kubernetes clients for accessing clusters
//   - clusterManager: Cluster manager for accessing cluster configurations
//   - logger: Structured logger for operation logging
//
// The handler manages:
//   - Kubernetes client acquisition and release
//   - Common resource operations (list, get, delete, update)
//   - Error handling and logging
func NewOperationHandler(
	clientPool *kubernetes.ClientPool,
	clusterManager *kubernetes.ClusterManager,
	fieldManager string,
	logger *logpkg.Logger,
) *OperationHandler {
	return &OperationHandler{
		clientPool:     clientPool,
		clusterManager: clusterManager,
		fieldManager:   fieldManager,
		logger:         logger,
	}
}

func (h *OperationHandler) getUserRestConfig(ctx context.Context, clusterID string) (*rest.Config, error) {
	config, err := h.clusterManager.GetExecRestConfig(ctx, clusterID, kubernetes.ExecIntentUser)
	if err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"error":      err.Error(),
		}).Error("Failed to get cluster config")
		return nil, fmt.Errorf("failed to get cluster config for %s: %w", clusterID, err)
	}
	return config, nil
}

// GetDynamicClient acquires a dynamic Kubernetes client for the specified cluster.
// Returns the client and a cleanup function that must be called when done.
//
// Parameters:
//   - ctx: Context for the operation
//   - clusterID: Kubernetes cluster identifier (context name from kubeconfig)
//
// Returns:
//   - dynamic.Interface: Dynamic Kubernetes client
//   - func(): Cleanup function to release the client
//   - error: Error if client acquisition fails
//
// Memory management:
// Caller must call the cleanup function when done to prevent resource leaks.
// The pool manages reference counting and TTL-based cleanup.
//
// Example:
//
//	client, cleanup, err := h.GetDynamicClient(ctx, clusterID)
//	if err != nil { return err }
//	defer cleanup()
func (h *OperationHandler) GetDynamicClient(
	ctx context.Context,
	clusterID string,
) (dynamic.Interface, func(), error) {
	// USER mutation: eager User intent — a user click MAY open a
	// browser on a LikelyInteractive cluster (acquireAllowed=true, no cooldown gate).
	// Impersonation stamped from ctx inside GetExecRestConfig.
	config, err := h.getUserRestConfig(ctx, clusterID)
	if err != nil {
		return nil, nil, err
	}
	// Before the pool: a pooled client keeps the config it was built from, and
	// the pool's contract is that every one of its clients reports warnings to
	// the request's collector (apply_warnings.go). The config is this call's own
	// copy, so setting a field on it touches no other caller.
	installWarningHandler(config)

	// Get dynamic client from pool
	client, cleanup, err := h.clientPool.GetDynamicClient(clusterID, config)
	if err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"error":      err.Error(),
		}).Error("Failed to get dynamic client")
		return nil, nil, fmt.Errorf("failed to get dynamic client for cluster %s: %w", clusterID, err)
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": clusterID,
	}).Debug("Acquired dynamic client")

	return client, cleanup, nil
}

// GetTypedClient acquires a typed Kubernetes clientset for the specified cluster.
// Returns the clientset and a cleanup function that must be called when done.
//
// Used for operations that require typed client (nodes, pods, etc.) instead of dynamic client.
//
// Usage:
//
//	clientset, cleanup, err := h.GetTypedClient(ctx, clusterID)
//	if err != nil { return err }
//	defer cleanup()
func (h *OperationHandler) GetTypedClient(
	ctx context.Context,
	clusterID string,
) (k8sclient.Interface, func(), error) {
	// USER mutation: eager User intent (acquireAllowed=true, no
	// cooldown gate). Impersonation stamped from ctx inside GetExecRestConfig.
	config, err := h.getUserRestConfig(ctx, clusterID)
	if err != nil {
		return nil, nil, err
	}

	// Get typed client from pool
	clientset, cleanup, err := h.clientPool.GetTypedClient(clusterID, config)
	if err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"cluster_id": clusterID,
			"error":      err.Error(),
		}).Error("Failed to get typed client")
		return nil, nil, fmt.Errorf("failed to get typed client for cluster %s: %w", clusterID, err)
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": clusterID,
	}).Debug("Acquired typed clientset")

	return clientset, cleanup, nil
}

// ListResources lists resources matching the provided selector.
// Supports both label selectors and field selectors.
//
// Parameters:
//   - ctx: Context for the operation
//   - client: Dynamic Kubernetes client
//   - gvr: GroupVersionResource for the resource type
//   - namespace: Kubernetes namespace (empty for cluster-scoped resources)
//   - labelSelector: Label selector string (e.g., "app=nginx,tier=backend")
//   - fieldSelector: Field selector string (e.g., "status.phase=Failed")
//
// Returns:
//   - []unstructured.Unstructured: List of matching resources
//   - error: Error if listing fails
//
// Memory efficiency:
// Uses Kubernetes API pagination if dealing with large result sets.
// Consider using informers for watch-based operations instead of repeated listing.
func (h *OperationHandler) ListResources(
	ctx context.Context,
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	namespace string,
	labelSelector string,
	fieldSelector string,
) ([]unstructured.Unstructured, error) {
	var resourceInterface dynamic.ResourceInterface
	if namespace != "" {
		resourceInterface = client.Resource(gvr).Namespace(namespace)
	} else {
		resourceInterface = client.Resource(gvr)
	}

	listOptions := metav1.ListOptions{
		LabelSelector: labelSelector,
		FieldSelector: fieldSelector,
	}

	list, err := resourceInterface.List(ctx, listOptions)
	if err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"gvr":            gvr.String(),
			"namespace":      namespace,
			"label_selector": labelSelector,
			"field_selector": fieldSelector,
			"error":          err.Error(),
		}).Error("Failed to list resources")
		return nil, fmt.Errorf("failed to list resources: %w", err)
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"gvr":            gvr.String(),
		"namespace":      namespace,
		"count":          len(list.Items),
		"label_selector": labelSelector,
		"field_selector": fieldSelector,
	}).Debug("Listed resources")

	return list.Items, nil
}

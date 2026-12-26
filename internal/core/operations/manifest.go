// Package operations provides GetManifest operation for retrieving resource manifests.
//
// GetManifest extracts Kubernetes resource manifests in YAML or JSON format.
// Supports export mode for removing runtime metadata (uid, resourceVersion, etc.)
// making the manifest suitable for re-applying to other clusters.
//
// Features:
// - YAML and JSON output formats
// - Export mode for clean manifests (removes runtime metadata)
// - Resource version tracking for optimistic locking
// - Support for all Kubernetes resource types
//
// Memory efficiency:
// - Direct serialization without intermediate copies
// - Efficient YAML/JSON encoding
// - Metadata cleanup in-place for export mode
package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/yamltext"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// GetManifest retrieves a Kubernetes resource manifest in YAML or JSON format.
//
// Parameters:
//   - ctx: Context for the operation
//   - req: GetManifest request containing resource identifier, format, and export flag
//
// Returns:
//   - *scoutv1.GetManifestResponse: Response containing manifest and resource version
//   - error: Error if operation fails
//
// Export mode removes:
//   - metadata.uid
//   - metadata.resourceVersion (kept in response field for optimistic locking)
//   - metadata.creationTimestamp
//   - metadata.deletionTimestamp
//   - metadata.managedFields
//   - metadata.selfLink
//   - status section (entire section)
//   - Auto-generated annotations (kubectl.kubernetes.io/*)
//
// The exported manifest can be safely applied to other clusters using ApplyManifest.
//
// Example:
//
//	resp, err := handler.GetManifest(ctx, &scoutv1.GetManifestRequest{
//	    Resource: &scoutv1.ResourceIdentifier{
//	        ClusterId: "prod",
//	        Namespace: "default",
//	        ResourceType: "deployments",
//	        Name: "nginx",
//	    },
//	    Format: scoutv1.GetManifestRequest_YAML,
//	    Export: true,
//	})
func (h *OperationHandler) GetManifest(
	ctx context.Context,
	req *scoutv1.GetManifestRequest,
) (*scoutv1.GetManifestResponse, error) {
	if req.Resource == nil {
		return nil, fmt.Errorf("resource identifier is required")
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.Resource.ClusterId,
		"namespace":     req.Resource.Namespace,
		"resource_type": req.Resource.ResourceType,
		"name":          req.Resource.Name,
		"format":        req.Format.String(),
		"export":        req.Export,
	}).Info("GetManifest request")

	// Get dynamic client
	client, cleanup, err := h.GetDynamicClient(ctx, req.Resource.ClusterId)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	// Parse resource type to GVR using the unified ClusterManager.ParseGVR
	gvr, err := h.clusterManager.ParseGVRContext(ctx, req.Resource.ClusterId, req.Resource.ResourceType)
	if err != nil {
		return nil, fmt.Errorf("failed to parse resource type %q: %w", req.Resource.ResourceType, err)
	}

	// Get the resource
	resource, err := h.getResource(ctx, client, gvr, req.Resource.Namespace, req.Resource.Name)
	if err != nil {
		return nil, err
	}

	// Save original resource version for response
	resourceVersion := resource.GetResourceVersion()

	// Apply export mode if requested
	if req.Export {
		h.cleanupMetadataForExport(resource)
	}

	// Serialize to requested format
	var manifest string
	switch req.Format {
	case scoutv1.GetManifestRequest_YAML:
		manifest, err = h.serializeToYAML(resource)
	case scoutv1.GetManifestRequest_JSON:
		manifest, err = h.serializeToJSON(resource)
	default:
		// Default to YAML
		manifest, err = h.serializeToYAML(resource)
	}

	if err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error":  err.Error(),
			"format": req.Format.String(),
		}).Error("Failed to serialize manifest")
		return nil, fmt.Errorf("failed to serialize manifest: %w", err)
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":       req.Resource.ClusterId,
		"resource_type":    req.Resource.ResourceType,
		"name":             req.Resource.Name,
		"format":           req.Format.String(),
		"export":           req.Export,
		"resource_version": resourceVersion,
		"manifest_size":    len(manifest),
	}).Info("GetManifest completed")

	return &scoutv1.GetManifestResponse{
		Manifest:        manifest,
		ResourceVersion: resourceVersion,
	}, nil
}

// getResource retrieves a single resource by name.
func (h *OperationHandler) getResource(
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
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"gvr":       gvr.String(),
			"namespace": namespace,
			"name":      name,
			"error":     err.Error(),
		}).Error("Failed to get resource")
		return nil, fmt.Errorf("failed to get resource %s/%s: %w", namespace, name, err)
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"gvr":       gvr.String(),
		"namespace": namespace,
		"name":      name,
	}).Debug("Retrieved resource")

	return resource, nil
}

// cleanupMetadataForExport removes runtime metadata from the resource.
// This makes the manifest suitable for re-applying to other clusters.
func (h *OperationHandler) cleanupMetadataForExport(resource *unstructured.Unstructured) {
	metadata, found, err := unstructured.NestedMap(resource.Object, "metadata")
	if !found || err != nil {
		return
	}

	// Remove runtime fields
	delete(metadata, "uid")
	delete(metadata, "resourceVersion")
	delete(metadata, "creationTimestamp")
	delete(metadata, "deletionTimestamp")
	delete(metadata, "deletionGracePeriodSeconds")
	delete(metadata, "managedFields")
	delete(metadata, "selfLink")
	delete(metadata, "generation")

	// Clean up auto-generated annotations
	if annotations, found := metadata["annotations"].(map[string]interface{}); found {
		// Remove kubectl annotations
		for key := range annotations {
			if isKubectlAnnotation(key) {
				delete(annotations, key)
			}
		}
		// Remove empty annotations map
		if len(annotations) == 0 {
			delete(metadata, "annotations")
		}
	}

	// Update metadata
	_ = unstructured.SetNestedMap(resource.Object, metadata, "metadata")

	// Remove status section entirely
	delete(resource.Object, "status")

	h.logger.TypedDebug(logpkg.LogTypeKubernetes, "Cleaned up metadata for export")
}

func isKubectlAnnotation(key string) bool {
	return strings.HasPrefix(key, "kubectl.kubernetes.io/")
}

// restoreHidden gives edited, an export mode manifest about to replace live as
// a whole, what cleanupMetadataForExport took out of it and the replacement
// would delete: kubectl's annotations (without last-applied-configuration
// `kubectl apply` no longer removes fields dropped from the file) and the
// status of a kind that keeps it as an ordinary field. What edited has itself
// stays. The other fields export mode hides the API server keeps on its own.
func restoreHidden(edited, live *unstructured.Unstructured) {
	if status, ok := live.Object["status"]; ok {
		if _, own := edited.Object["status"]; !own {
			edited.Object["status"] = status
		}
	}
	restoreHiddenAnnotations(edited, live)
}

func restoreHiddenAnnotations(edited, live *unstructured.Unstructured) {
	metadata, ok := edited.Object["metadata"].(map[string]any)
	if !ok {
		return
	}
	annotations, ok := metadata["annotations"].(map[string]any)
	if !ok && metadata["annotations"] != nil {
		return // not a map: the API server refuses it
	}
	for key, value := range live.GetAnnotations() {
		if _, own := annotations[key]; own || !isKubectlAnnotation(key) {
			continue
		}
		if annotations == nil {
			annotations = map[string]any{}
			metadata["annotations"] = annotations
		}
		annotations[key] = value
	}
}

// serializeToYAML serializes the resource to YAML format.
func (h *OperationHandler) serializeToYAML(resource *unstructured.Unstructured) (string, error) {
	// Convert to YAML
	yamlBytes, err := yamltext.Marshal(resource.Object)
	if err != nil {
		return "", fmt.Errorf("failed to marshal to YAML: %w", err)
	}

	return string(yamlBytes), nil
}

// serializeToJSON serializes the resource to JSON format with indentation.
func (h *OperationHandler) serializeToJSON(resource *unstructured.Unstructured) (string, error) {
	// Convert to JSON with indentation
	jsonBytes, err := json.MarshalIndent(resource.Object, "", "  ")
	if err != nil {
		return "", fmt.Errorf("failed to marshal to JSON: %w", err)
	}

	return string(jsonBytes), nil
}

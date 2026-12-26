// Package operations — PatchResource: generic partial-patch primitive.
//
// PatchResource applies a merge-patch (application/merge-patch+json) or a
// json-patch (application/json-patch+json) to a single Kubernetes resource via
// the dynamic client. Unlike ApplyManifest (full SSA), it forwards the raw patch
// bytes straight to resourceInterface.Patch with no intermediate copy.
//
// Constraints honored:
//   - reference-counting: GetDynamicClient + deferred cleanup
//   - memory-efficiency: raw patch bytes forwarded, no re-marshal
//   - no StrategicMergePatch (MERGE/JSON only)
//   - 1MB patch-size bound (MaxManifestSize) → InvalidArgument
package operations

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PatchResource applies a MERGE or JSON patch to a single resource.
//
// Parameters:
//   - ctx: Context for the operation
//   - req: PatchResourceRequest with resource identifier, patch type, and raw patch bytes
//
// Returns:
//   - *scoutv1.PatchResourceResponse: patched object + resourceVersion
//   - error: error if validation, GVR resolution, or the patch call fails
func (h *OperationHandler) PatchResource(
	ctx context.Context,
	req *scoutv1.PatchResourceRequest,
) (*scoutv1.PatchResourceResponse, error) {
	if req.Resource == nil || req.Resource.ClusterId == "" {
		return nil, fmt.Errorf("cluster_id is required")
	}
	if req.Resource.ResourceType == "" || req.Resource.Name == "" {
		return nil, fmt.Errorf("resource_type and name are required")
	}
	if len(req.Patch) == 0 {
		return nil, fmt.Errorf("patch is required")
	}
	if len(req.Patch) > MaxManifestSize {
		return nil, fmt.Errorf("invalid argument: patch size exceeds maximum allowed size of %d bytes", MaxManifestSize)
	}

	patchType, err := resolvePatchType(req.PatchType)
	if err != nil {
		return nil, err
	}

	clusterID := req.Resource.ClusterId
	client, cleanup, err := h.GetDynamicClient(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	defer cleanup() // must release the pooled lease

	return h.patchResourceWithClient(ctx, client, req, patchType)
}

// patchResourceWithClient is the apiserver-facing core of PatchResource, split
// out so it takes the dynamic client as a parameter (mirroring applyResource).
// This is the testability seam: unit tests inject a fake dynamic client here,
// while the public PatchResource owns validation + the pooled-client lease.
// Behaviour is identical to the previous inline implementation.
func (h *OperationHandler) patchResourceWithClient(
	ctx context.Context,
	client dynamic.Interface,
	req *scoutv1.PatchResourceRequest,
	patchType types.PatchType,
) (*scoutv1.PatchResourceResponse, error) {
	clusterID := req.Resource.ClusterId

	// GVR direct from resource_type (already plural) — no pluralize.
	gvr, err := h.clusterManager.ParseGVRContext(ctx, clusterID, req.Resource.ResourceType)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve GVR for %q: %w", req.Resource.ResourceType, err)
	}

	namespace := req.Resource.Namespace
	ri := selectResourceInterface(client, gvr, namespace) // shared helper

	opts := metav1.PatchOptions{FieldManager: ActionFieldManager}
	if req.FieldManager != "" {
		opts.FieldManager = req.FieldManager
	}
	if req.DryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id": clusterID,
		"gvr":        gvr.String(),
		"namespace":  namespace,
		"name":       req.Resource.Name,
		"patch_type": req.PatchType.String(),
		"patch_size": len(req.Patch),
		"dry_run":    req.DryRun,
	}).Info("PatchResource request")

	// Forward raw bytes — no intermediate copy (memory efficiency).
	result, err := ri.Patch(ctx, req.Resource.Name, patchType, req.Patch, opts)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, fmt.Errorf("resource not found: %w", err)
		}
		return nil, fmt.Errorf("failed to patch resource: %w", err)
	}

	obj, err := h.convertToProtoStruct(result.Object) // reuse the apply path's struct conversion (apply.go)
	if err != nil {
		return nil, fmt.Errorf("failed to convert patched object: %w", err)
	}

	return &scoutv1.PatchResourceResponse{
		Object:          obj,
		ResourceVersion: result.GetResourceVersion(),
	}, nil
}

// resolvePatchType maps the proto PatchType to a Kubernetes apimachinery patch
// type. MERGE/JSON only — StrategicMergePatch is out of scope (decision.yaml).
func resolvePatchType(pt scoutv1.PatchResourceRequest_PatchType) (types.PatchType, error) {
	switch pt {
	case scoutv1.PatchResourceRequest_MERGE:
		return types.MergePatchType, nil
	case scoutv1.PatchResourceRequest_JSON:
		return types.JSONPatchType, nil
	default:
		return "", fmt.Errorf("invalid argument: unsupported patch_type %v", pt)
	}
}

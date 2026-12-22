// actions.go — the Wails bridge of ActionService's manifest operations
// (GetManifest, ApplyManifest, PatchResource): it calls the in-process Scout and
// turns the proto responses into the maps the frontend's ScoutClientAdapter
// reads. Optional fields of an apply result (reason, fieldErrors, the API
// server's warnings) are set only when present, so the frontend sees undefined
// for "none" on both transports — the gRPC-Web adapter maps proto3 zero values
// the same way.
package backend

import (
	"context"
	"fmt"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ═══════════════════════════════════════════════════════════════════════════
// ActionService - Manifest Operations
// ═══════════════════════════════════════════════════════════════════════════

// mapFormat converts format string to proto enum
func mapFormat(format string) scoutv1.GetManifestRequest_Format {
	switch format {
	case "json":
		return scoutv1.GetManifestRequest_JSON
	default:
		return scoutv1.GetManifestRequest_YAML
	}
}

// mapApplyStatus converts proto status enum to string (uppercase to match TypeScript types)
func mapApplyStatus(status scoutv1.ApplyManifestResponse_Status) string {
	switch status {
	case scoutv1.ApplyManifestResponse_SUCCESS:
		return "SUCCESS"
	case scoutv1.ApplyManifestResponse_UNCHANGED:
		return "UNCHANGED"
	default:
		return "FAILED"
	}
}

// mapApplyAction converts proto Action enum to string
func mapApplyAction(action scoutv1.ResourceApplyResult_Action) string {
	switch action {
	case scoutv1.ResourceApplyResult_CREATED:
		return "CREATED"
	case scoutv1.ResourceApplyResult_UPDATED:
		return "UPDATED"
	case scoutv1.ResourceApplyResult_UNCHANGED:
		return "UNCHANGED"
	default:
		return "ACTION_UNSPECIFIED"
	}
}

// mapApplyMode converts a mode string to the proto enum.
// The apply strategy is carried as a string on the Wails bridge and mapped here.
// Empty means SERVER_SIDE_APPLY (callers that omit the mode send an empty string); an unknown
// non-empty mode is an error, never SSA — a CREATE must not turn into a patch of
// an existing object.
func mapApplyMode(mode string) (scoutv1.ApplyMode, error) {
	switch mode {
	case "", "SERVER_SIDE_APPLY":
		return scoutv1.ApplyMode_SERVER_SIDE_APPLY, nil
	case "UPDATE":
		return scoutv1.ApplyMode_UPDATE, nil
	case "CREATE":
		return scoutv1.ApplyMode_CREATE, nil
	default:
		return 0, fmt.Errorf("unknown apply mode %q", mode)
	}
}

// mapFieldErrors maps per-field validation causes for the Wails bridge.
func mapFieldErrors(causes []*scoutv1.FieldCause) []map[string]interface{} {
	var out []map[string]interface{}
	for _, c := range causes {
		out = append(out, map[string]interface{}{
			"field":   c.Field,
			"message": c.Message,
			"type":    c.Type,
		})
	}
	return out
}

// mapPatchType converts a patch-type string to the proto enum. Empty/unknown → MERGE.
// The patch strategy is carried as a string on the Wails bridge and mapped here.
func mapPatchType(patchType string) scoutv1.PatchResourceRequest_PatchType {
	switch patchType {
	case "JSON":
		return scoutv1.PatchResourceRequest_JSON
	default:
		return scoutv1.PatchResourceRequest_MERGE
	}
}

// mapConflicts maps a proto FieldConflict slice → []map for the Wails bridge.
// Structured field-ownership conflicts are surfaced to the frontend.
func mapConflicts(cs []*scoutv1.FieldConflict) []map[string]interface{} {
	var out []map[string]interface{}
	for _, c := range cs {
		out = append(out, map[string]interface{}{
			"fieldPath": c.FieldPath,
			"manager":   c.Manager,
		})
	}
	return out
}

// GetManifest returns resource YAML/JSON with resourceVersion for optimistic locking
//
// Parameters:
//   - clusterId: Target cluster ID
//   - namespace: Resource namespace (empty for cluster-scoped)
//   - resourceType: Resource type plural (e.g., "pods", "deployments")
//   - name: Resource name
//   - format: Output format ("yaml" or "json")
//   - exportMode: Remove runtime metadata (managedFields, uid, etc.)
//
// Returns: map with "manifest" (string) and "resourceVersion" (string)
func (b *ScoutBackend) GetManifest(
	clusterId, namespace, resourceType, name string,
	format string,
	exportMode bool,
) (map[string]interface{}, error) {
	ctx := context.Background()

	resp, err := b.actionClient.GetManifest(ctx, &scoutv1.GetManifestRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId:    clusterId,
			Namespace:    namespace,
			ResourceType: resourceType,
			Name:         name,
		},
		Format: mapFormat(format),
		Export: exportMode,
	})
	if err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"manifest":        resp.Manifest,
		"resourceVersion": resp.ResourceVersion,
	}, nil
}

// ApplyManifest applies YAML/JSON manifest to cluster
//
// Parameters:
//   - clusterId: Target cluster ID
//   - manifest: YAML/JSON manifest string (supports multi-doc YAML)
//   - dryRun: Validate only, don't apply (default: false)
//   - force: Force apply, resolve field conflicts (default: false)
//   - fieldManager: SSA field manager name (empty = Scout default from env/config)
//   - mode: apply strategy "SERVER_SIDE_APPLY" (default, also ""), "UPDATE" (full PUT)
//     or "CREATE" (create only); anything else is an error
//
// Returns: map with "success" (bool), "status" (string), "message" (string), "resourceVersion" (string),
// and "conflicts" ([]map of fieldPath/manager) on a force=false SSA conflict.
func (b *ScoutBackend) ApplyManifest(
	clusterId string,
	manifest string,
	dryRun bool,
	force bool,
	fieldManager string,
	mode string,
) (map[string]interface{}, error) {
	ctx := context.Background()

	applyMode, err := mapApplyMode(mode)
	if err != nil {
		return nil, err
	}
	resp, err := b.actionClient.ApplyManifest(ctx, &scoutv1.ApplyManifestRequest{
		ClusterId:    clusterId,
		Manifest:     manifest,
		DryRun:       dryRun,
		Force:        force,
		FieldManager: fieldManager, // pass-through: empty = Scout resolves from env/default
		Mode:         applyMode,
	})
	if err != nil {
		return nil, err
	}

	success := resp.Status != scoutv1.ApplyManifestResponse_FAILED
	message := resp.ErrorMessage
	if message == "" {
		if success {
			message = "Applied successfully"
		} else {
			message = "Apply failed"
		}
	}

	var results []map[string]interface{}
	for _, r := range resp.Results {
		results = append(results, mapApplyResult(r))
	}

	return map[string]interface{}{
		"success":         success,
		"status":          mapApplyStatus(resp.Status),
		"message":         message,
		"resourceVersion": resp.ResourceVersion,
		"results":         results,
		"total":           resp.Total,
		"successful":      resp.Successful,
		"failed":          resp.Failed,
		"unchanged":       resp.Unchanged,
		"conflicts":       mapConflicts(resp.Conflicts), // aggregate conflicts
	}, nil
}

// mapApplyResult maps one document's apply result for the Wails bridge. The
// optional keys are set only when present (see the file header).
func mapApplyResult(r *scoutv1.ResourceApplyResult) map[string]interface{} {
	result := map[string]interface{}{
		"documentIndex":   r.DocumentIndex,
		"apiVersion":      r.ApiVersion,
		"kind":            r.Kind,
		"name":            r.Name,
		"namespace":       r.Namespace,
		"status":          mapApplyStatus(r.Status),
		"errorMessage":    r.ErrorMessage,
		"resourceVersion": r.ResourceVersion,
		"action":          mapApplyAction(r.Action),
		"conflicts":       mapConflicts(r.Conflicts), // per-doc conflicts
	}
	// The Kubernetes StatusReason of a failed document.
	if r.Reason != "" {
		result["reason"] = r.Reason
	}
	// Per-field causes of a validation refusal.
	if len(r.FieldErrors) > 0 {
		result["fieldErrors"] = mapFieldErrors(r.FieldErrors)
	}
	// The API server's warnings, and how many were left out.
	if len(r.Warnings) > 0 {
		result["warnings"] = r.Warnings
	}
	if r.WarningsOmitted > 0 {
		result["warningsOmitted"] = r.WarningsOmitted
	}
	return result
}

// PatchResource applies a minimal RFC-7386 merge / RFC-6902 JSON patch to a single resource.
// Returns {object, resourceVersion}. A returned (non-error) response = success;
// an error = failure. The raw gRPC error is returned unmodified so its status code token
// survives to the frontend's dual-transport error mapper.
//
// Parameters:
//   - clusterId/namespace/resourceType/name: resource identity (resourceType plural)
//   - patchType: "MERGE" (default) or "JSON"
//   - patch: minimal patch body (NEVER a full object)
//   - dryRun: validate only
//   - fieldManager: SSA field manager name (empty = Scout default)
func (b *ScoutBackend) PatchResource(
	clusterId, namespace, resourceType, name string,
	patchType string,
	patch string,
	dryRun bool,
	fieldManager string,
) (map[string]interface{}, error) {
	ctx := context.Background()

	resp, err := b.actionClient.PatchResource(ctx, &scoutv1.PatchResourceRequest{
		Resource: &scoutv1.ResourceIdentifier{
			ClusterId:    clusterId,
			Namespace:    namespace,
			ResourceType: resourceType,
			Name:         name,
		},
		PatchType:    mapPatchType(patchType),
		Patch:        []byte(patch),
		DryRun:       dryRun,
		FieldManager: fieldManager,
	})
	if err != nil {
		return nil, err
	}

	var object map[string]interface{}
	if resp.Object != nil {
		object = resp.Object.AsMap()
	}
	return map[string]interface{}{
		"object":          object,
		"resourceVersion": resp.ResourceVersion,
	}, nil
}

// Package operations provides ApplyManifest operation for Server-Side Apply.
//
// ApplyManifest implements Kubernetes Server-Side Apply (SSA) for declarative
// resource management. SSA provides field-level conflict detection and ownership
// tracking, making it superior to Client-Side Apply for multi-manager scenarios.
//
// Features:
//   - Server-Side Apply (SSA) with field ownership tracking
//   - UPDATE (full PUT) and CREATE (new objects only) modes
//   - Each document's resource type from its apiVersion + kind via discovery, or
//     from a CRD applied earlier in the same manifest (apply_crd.go)
//   - Per-field validation causes (field_errors) for Invalid / BadRequest
//   - Strict field validation: an unknown or misplaced field fails, never dropped
//   - Dry-run mode for validation without actual changes
//   - Force apply for conflict resolution
//   - remove_missing: what the manifest no longer has goes, previewed first
//     (deploy.go)
//   - Customizable field manager name
//   - YAML or JSON, several documents, Lists and JSON arrays expanded into
//     their items — read as kubectl reads a file (apply_parse.go)
//   - Idempotency detection (UNCHANGED status)
//   - The API server's warnings per document, bounded (apply_warnings.go)
package operations

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"regexp"

	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/yamltext"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	// MaxManifestSize is the maximum allowed manifest size (1MB)
	// This prevents memory exhaustion from extremely large manifests
	MaxManifestSize = 1024 * 1024 // 1MB

	// applyFieldValidation is sent with every write of ApplyManifest, as kubectl
	// does. Without it the server's default (Warn) drops an unknown or misplaced
	// field and only warns in a header: a PUT of `capabilities` under the pod's
	// securityContext (it belongs to a container's) left the object as it was
	// and the save reported "no changes". Strict fails it with the field's path.
	applyFieldValidation = metav1.FieldValidationStrict
)

// applyResult contains the result of applying a single resource.
// Used internally to pass status, resourceVersion, and action between functions.
type applyResult struct {
	Status          scoutv1.ApplyManifestResponse_Status
	ResourceVersion string
	Action          scoutv1.ResourceApplyResult_Action
	// Err carries the typed apply error (e.g. *apierrors.StatusError) up to the
	// per-document result-build site so the conflict wiring can call
	// apierrors.IsConflict + read Details.Causes before the error is collapsed to
	// a string in ResourceApplyResult.ErrorMessage.
	Err error
	// Preview is what a remove_missing document takes away and leaves (deploy.go).
	Preview *scoutv1.DeployPreview
}

// ApplyManifest applies a Kubernetes manifest using Server-Side Apply (SSA).
//
// Parameters:
//   - ctx: Context for the operation
//   - req: ApplyManifest request containing cluster ID, manifest, and options
//
// Returns:
//   - *scoutv1.ApplyManifestResponse: Response with status, object, and resource version
//   - error: Error if operation fails
//
// Server-Side Apply benefits:
//   - Field-level ownership tracking (multiple managers can own different fields)
//   - Conflict detection and resolution
//   - Automatic three-way merge
//   - Better support for declarative workflows
//
// Dry-run mode:
// When dry_run=true, the server validates the manifest and returns what would
// be applied, but does not persist any changes. Useful for pre-flight validation.
//
// Force apply:
// When force=true, conflicts are resolved by taking ownership of conflicting fields.
// Use with caution as it may override changes made by other field managers.
//
// Field manager:
// Tracks which component/user owns which fields. Default is "kubectl-client-side-apply".
// Different field managers can manage different fields of the same resource.
//
// Several objects:
// A manifest of several documents, a List or a JSON array (apply_parse.go)
// applies its objects sequentially. If one fails, the operation continues
// with remaining resources (best-effort approach).
//
// Example:
//
//	resp, err := handler.ApplyManifest(ctx, &scoutv1.ApplyManifestRequest{
//	    ClusterId: "prod",
//	    Manifest: yamlContent,
//	    DryRun: false,
//	    Force: false,
//	})
func (h *OperationHandler) ApplyManifest(
	ctx context.Context,
	req *scoutv1.ApplyManifestRequest,
) (*scoutv1.ApplyManifestResponse, error) {
	if err := validateApplyManifestRequest(req); err != nil {
		return nil, err
	}
	fieldManager := resolveFieldManager(req.FieldManager)

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"manifest_size": len(req.Manifest),
		"dry_run":       req.DryRun,
		"force":         req.Force,
		"mode":          req.Mode.String(),
		"field_manager": fieldManager,
	}).Info("ApplyManifest request")

	client, cleanup, err := h.applyClient(ctx, req.ClusterId)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	// Parse manifest(s): YAML or JSON, several documents, lists expanded (apply_parse.go)
	resources, err := parseManifest(req.Manifest)
	if err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Error("Failed to parse manifest")
		return &scoutv1.ApplyManifestResponse{
			Status:       scoutv1.ApplyManifestResponse_FAILED,
			ErrorMessage: fmt.Sprintf("failed to parse manifest: %v", err),
		}, nil // Return response with FAILED status, not error
	}

	if len(resources) == 0 {
		return &scoutv1.ApplyManifestResponse{
			Status:       scoutv1.ApplyManifestResponse_FAILED,
			ErrorMessage: "no valid resources found in manifest",
		}, nil
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"resource_count": len(resources),
	}).Debug("Parsed manifest resources")

	results, counts, err := h.applyManifestResources(ctx, req, client, resources, fieldManager)
	if err != nil {
		return nil, err
	}
	successful, failed, unchanged := counts.successful, counts.failed, counts.unchanged

	// Determine aggregated status
	status := h.calculateStatus(successful, failed, unchanged, int32(len(resources)))

	// Build response
	response := &scoutv1.ApplyManifestResponse{
		Status:     status,
		Results:    results,
		Total:      int32(len(resources)),
		Successful: successful,
		Failed:     failed,
		Unchanged:  unchanged,
	}

	// Backwards compatibility: fill legacy fields from results[0]
	if len(results) > 0 {
		h.fillLegacyFields(response, results[0])
	}

	// Conflict detail: mirror every per-document conflict onto the
	// top-level response so a single-doc or multi-doc consumer can read the
	// aggregated conflicts[] without walking results[]. Per-document FAILED status
	// is unchanged; multi-doc aggregation stays PARTIAL_SUCCESS via calculateStatus.
	appendApplyConflicts(response, results)

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"cluster_id":    req.ClusterId,
		"field_manager": fieldManager,
		"dry_run":       req.DryRun,
		"force":         req.Force,
		"mode":          req.Mode.String(),
		"total":         len(resources),
		"successful":    successful,
		"failed":        failed,
		"unchanged":     unchanged,
		"status":        status.String(),
	}).Info("ApplyManifest completed")

	return response, nil
}

// applyClient is the dynamic client of one ApplyManifest request, at the rate
// of a bulk operation: a deploy sends several requests per document, and at
// client-go's own 5 a second a manifest of thirty objects took half a minute.
func (h *OperationHandler) applyClient(ctx context.Context, clusterID string) (dynamic.Interface, func(), error) {
	config, err := h.bulkRestConfig(ctx, clusterID)
	if err != nil {
		return nil, nil, err
	}
	installWarningHandler(config)
	client, release, err := kubernetes.NewRequestDynamicClient(config)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get dynamic client for cluster %s: %w", clusterID, err)
	}
	return client, release, nil
}

func appendApplyConflicts(
	response *scoutv1.ApplyManifestResponse,
	results []*scoutv1.ResourceApplyResult,
) {
	for _, result := range results {
		response.Conflicts = append(response.Conflicts, result.Conflicts...)
	}
}

func validateApplyManifestRequest(req *scoutv1.ApplyManifestRequest) error {
	if req.ClusterId == "" {
		return fmt.Errorf("cluster_id is required")
	}
	if req.Manifest == "" {
		return fmt.Errorf("manifest is required")
	}
	if len(req.Manifest) > MaxManifestSize {
		return fmt.Errorf("manifest size exceeds maximum allowed size of %d bytes", MaxManifestSize)
	}
	if !IsKnownApplyMode(req.Mode) {
		return fmt.Errorf("invalid argument: unknown apply mode %d", req.Mode)
	}
	return nil
}

// IsKnownApplyMode reports whether mode is one this build implements. An
// unknown mode is refused as a whole request, before any document is touched:
// treating it as the default SSA would let a CREATE from a newer client patch an
// existing object.
func IsKnownApplyMode(mode scoutv1.ApplyMode) bool {
	switch mode {
	case scoutv1.ApplyMode_SERVER_SIDE_APPLY, scoutv1.ApplyMode_UPDATE, scoutv1.ApplyMode_CREATE:
		return true
	}
	return false
}

type applyManifestCounts struct {
	successful int32
	failed     int32
	unchanged  int32
}

func (h *OperationHandler) applyManifestResources(
	ctx context.Context,
	req *scoutv1.ApplyManifestRequest,
	client dynamic.Interface,
	resources []*unstructured.Unstructured,
	fieldManager string,
) ([]*scoutv1.ResourceApplyResult, applyManifestCounts, error) {
	results := make([]*scoutv1.ResourceApplyResult, 0, len(resources))
	counts := applyManifestCounts{}
	// CRDs this request applies, for its later objects (apply_crd.go). A
	// dry-run creates none, so it records none.
	declared := declaredKinds{}
	ctx = withDeclaredKinds(ctx, declared)
	// The response-wide cap on warning texts (apply_warnings.go).
	budget := newWarningBudget()
	var deploy func(ctx context.Context, i int) (*scoutv1.ResourceApplyResult, error)
	if req.RemoveMissing && req.Mode == scoutv1.ApplyMode_SERVER_SIDE_APPLY {
		optionsOf := deployOptionsFor(req, fieldManager, len(resources))
		repeated := repeatedObjects(resources)
		deploy = func(ctx context.Context, i int) (*scoutv1.ResourceApplyResult, error) {
			return h.documentResult(ctx, resources[i], req.Mode, i, func(ctx context.Context) (applyResult, error) {
				if err := repeated[i]; err != nil {
					return applyResult{}, err
				}
				return h.deployResource(ctx, req.ClusterId, client, resources[i], optionsOf(i))
			})
		}
	}
	for i, resource := range resources {
		if ctx.Err() != nil {
			results = append(results, h.canceledApplyResult(ctx, resource, i))
			counts.failed++
			continue
		}
		var result *scoutv1.ResourceApplyResult
		var err error
		if deploy != nil {
			result, err = deploy(ctx, i)
		} else {
			result, err = h.applyResourceWithResult(ctx, req.ClusterId, client, resource,
				fieldManager, req.DryRun, req.Force, req.Mode, req.FromExport, i)
		}
		results = append(results, result)
		if err != nil {
			return nil, applyManifestCounts{}, err
		}
		budget.trim(result)
		switch result.Status {
		case scoutv1.ApplyManifestResponse_SUCCESS:
			counts.successful++
		case scoutv1.ApplyManifestResponse_FAILED:
			counts.failed++
		case scoutv1.ApplyManifestResponse_UNCHANGED:
			counts.unchanged++
		}
		if !req.DryRun && result.Status != scoutv1.ApplyManifestResponse_FAILED {
			recordDeclaredKind(declared, resource)
		}
	}
	return results, counts, nil
}

func (h *OperationHandler) canceledApplyResult(
	ctx context.Context,
	resource *unstructured.Unstructured,
	documentIndex int,
) *scoutv1.ResourceApplyResult {
	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"document_index": documentIndex,
		"kind":           resource.GetKind(),
		"name":           resource.GetName(),
		"reason":         ctx.Err().Error(),
	}).Warn("Skipping resource due to context cancellation")
	return &scoutv1.ResourceApplyResult{
		DocumentIndex: int32(documentIndex),
		ApiVersion:    resource.GetAPIVersion(),
		Kind:          resource.GetKind(),
		Name:          resource.GetName(),
		Namespace:     resource.GetNamespace(),
		Status:        scoutv1.ApplyManifestResponse_FAILED,
		ErrorMessage:  fmt.Sprintf("context canceled: %v", ctx.Err()),
	}
}

// applyResource applies a single resource using Server-Side Apply.
// Returns applyResult with status, resourceVersion, and action (CREATED/UPDATED/UNCHANGED).
// ctx may carry the request's declared kinds (withDeclaredKinds, set by
// applyManifestResources): CRDs applied earlier in the same manifest.
func (h *OperationHandler) applyResource(
	ctx context.Context,
	clusterID string,
	client dynamic.Interface,
	resource *unstructured.Unstructured,
	fieldManager string,
	dryRun bool,
	force bool,
	mode scoutv1.ApplyMode,
	fromExport bool,
) (applyResult, error) {
	// Determine GVR from resource (apply_crd.go: a CRD of this request first)
	gvr, err := h.documentGVR(ctx, clusterID, client, resource)
	if err != nil {
		// Error before GET - action unknown
		return applyResult{}, err
	}

	namespace := resource.GetNamespace()
	name := resource.GetName()

	// Get the appropriate resource interface (shared with PatchResource).
	resourceInterface := selectResourceInterface(client, gvr, namespace)

	if mode == scoutv1.ApplyMode_CREATE {
		return h.createResource(ctx, resourceInterface, resource, gvr, fieldManager, dryRun)
	}

	existing, existingResourceVersion, action := h.inspectExistingResource(ctx, resourceInterface, name)
	patchOptions := buildApplyPatchOptions(fieldManager, dryRun, force)

	// Without a resourceVersion updateResource refuses the manifest.
	if mode == scoutv1.ApplyMode_UPDATE && resource.GetResourceVersion() != "" {
		live := existing
		if live == nil {
			// Never replace an object that was not read: of some kinds (Role,
			// Lease) the API server creates a deleted one anew on a PUT, and
			// what the manifest lacks would be lost. This read says why the one
			// above failed, or finds the object.
			if live, err = resourceInterface.Get(ctx, name, metav1.GetOptions{}); err != nil {
				return applyResult{Action: action, Err: err}, fmt.Errorf("failed to read the resource before the update: %w", err)
			}
		}
		if fromExport {
			// Of the version the update replaces: with another one in the
			// manifest the API server refuses it.
			restoreHidden(resource, live)
		}
	}

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"gvr":           gvr.String(),
		"namespace":     namespace,
		"name":          name,
		"field_manager": fieldManager,
		"dry_run":       dryRun,
		"force":         force,
		"action":        action.String(),
		"mode":          mode.String(),
	}).Debug("Applying resource")

	result, failedResult, err := applyResourceByMode(
		ctx, resourceInterface, resource, name, fieldManager, dryRun, mode, patchOptions, action,
	)
	if err != nil {
		return failedResult, err
	}
	status, action := h.classifyApplyResult(existing, result, existingResourceVersion, dryRun, action)

	return applyResult{
		Status:          status,
		ResourceVersion: result.GetResourceVersion(),
		Action:          action,
	}, nil
}

// createResource is the CREATE mode: a plain Create, so an occupied
// name fails with AlreadyExists instead of changing the existing object. No GET
// before it — Create itself decides — and no UNCHANGED classification: a
// created object is always new. force does not apply.
func (h *OperationHandler) createResource(
	ctx context.Context,
	resourceInterface dynamic.ResourceInterface,
	resource *unstructured.Unstructured,
	gvr schema.GroupVersionResource,
	fieldManager string,
	dryRun bool,
) (applyResult, error) {
	options := metav1.CreateOptions{FieldManager: fieldManager, FieldValidation: applyFieldValidation}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"gvr":           gvr.String(),
		"namespace":     resource.GetNamespace(),
		"name":          resource.GetName(),
		"field_manager": fieldManager,
		"dry_run":       dryRun,
		"mode":          scoutv1.ApplyMode_CREATE.String(),
	}).Debug("Creating resource")

	created, err := resourceInterface.Create(ctx, resource, options)
	if err != nil {
		wrapped := fmt.Errorf("failed to create resource: %w", err)
		return applyResult{Action: scoutv1.ResourceApplyResult_ACTION_UNSPECIFIED, Err: err}, wrapped
	}
	return applyResult{
		Status:          scoutv1.ApplyManifestResponse_SUCCESS,
		ResourceVersion: created.GetResourceVersion(),
		Action:          scoutv1.ResourceApplyResult_CREATED,
	}, nil
}

func (h *OperationHandler) inspectExistingResource(
	ctx context.Context,
	resourceInterface dynamic.ResourceInterface,
	name string,
) (*unstructured.Unstructured, string, scoutv1.ResourceApplyResult_Action) {
	existing, err := resourceInterface.Get(ctx, name, metav1.GetOptions{})
	if errors.IsNotFound(err) {
		return nil, "", scoutv1.ResourceApplyResult_CREATED
	}
	if err != nil {
		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Debug("GET before apply failed (non-NotFound), proceeding with apply")
		return nil, "", scoutv1.ResourceApplyResult_ACTION_UNSPECIFIED
	}
	return existing, existing.GetResourceVersion(), scoutv1.ResourceApplyResult_UPDATED
}

func buildApplyPatchOptions(fieldManager string, dryRun, force bool) metav1.PatchOptions {
	options := metav1.PatchOptions{FieldManager: fieldManager, FieldValidation: applyFieldValidation}
	if force {
		options.Force = &force
	}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	return options
}

func applyResourceByMode(
	ctx context.Context,
	resourceInterface dynamic.ResourceInterface,
	resource *unstructured.Unstructured,
	name string,
	fieldManager string,
	dryRun bool,
	mode scoutv1.ApplyMode,
	patchOptions metav1.PatchOptions,
	action scoutv1.ResourceApplyResult_Action,
) (*unstructured.Unstructured, applyResult, error) {
	switch mode {
	case scoutv1.ApplyMode_SERVER_SIDE_APPLY:
		return serverSideApply(ctx, resourceInterface, resource, name, patchOptions, action)
	case scoutv1.ApplyMode_UPDATE:
		return updateResource(ctx, resourceInterface, resource, fieldManager, dryRun, action)
	default:
		// CREATE has its own path (createResource); anything else was refused by
		// validateApplyManifestRequest — never fall back to SSA here.
		err := fmt.Errorf("invalid argument: apply mode %s is not handled here", mode)
		return nil, applyResult{Action: action, Err: err}, err
	}
}

func serverSideApply(
	ctx context.Context,
	resourceInterface dynamic.ResourceInterface,
	resource *unstructured.Unstructured,
	name string,
	patchOptions metav1.PatchOptions,
	action scoutv1.ResourceApplyResult_Action,
) (*unstructured.Unstructured, applyResult, error) {
	// A manifest read in full holds what the API server refuses in an apply:
	// managedFields, the uid when the document was renamed or the object made
	// anew, and a resourceVersion of a new object. Of an existing one it is a
	// lock, which force is there to override.
	resource.SetManagedFields(nil)
	resource.SetUID("")
	resource.SetCreationTimestamp(metav1.Time{})
	if patchOptions.Force != nil && *patchOptions.Force || action == scoutv1.ResourceApplyResult_CREATED {
		resource.SetResourceVersion("")
	}
	data, err := json.Marshal(resource)
	if err != nil {
		return nil, applyResult{Action: action}, fmt.Errorf("failed to marshal resource: %w", err)
	}
	// The API server reads this body as YAML.
	result, err := resourceInterface.Patch(ctx, name, types.ApplyPatchType, yamltext.EscapeJSON(data), patchOptions)
	if err != nil {
		return nil, applyResult{Action: action, Err: err}, fmt.Errorf("failed to apply resource: %w", err)
	}
	return result, applyResult{}, nil
}

// updateResource is the UPDATE mode: a full PUT guarded by the manifest's
// resourceVersion (optimistic lock).
func updateResource(
	ctx context.Context,
	resourceInterface dynamic.ResourceInterface,
	resource *unstructured.Unstructured,
	fieldManager string,
	dryRun bool,
	action scoutv1.ResourceApplyResult_Action,
) (*unstructured.Unstructured, applyResult, error) {
	resource.SetManagedFields(nil)
	resource.SetUID("")
	resource.SetCreationTimestamp(metav1.Time{})
	if resource.GetResourceVersion() == "" {
		err := fmt.Errorf("invalid argument: resourceVersion is required for UPDATE (optimistic lock)")
		return nil, applyResult{Action: action, Err: err}, err
	}
	updateOptions := metav1.UpdateOptions{FieldManager: fieldManager, FieldValidation: applyFieldValidation}
	if dryRun {
		updateOptions.DryRun = []string{metav1.DryRunAll}
	}
	result, err := resourceInterface.Update(ctx, resource, updateOptions)
	if errors.IsConflict(err) {
		wrapped := fmt.Errorf("conflict: optimistic lock failed on UPDATE: %w", err)
		return nil, applyResult{Action: action, Err: wrapped}, wrapped
	}
	if err != nil {
		wrapped := fmt.Errorf("failed to update resource: %w", err)
		return nil, applyResult{Action: action, Err: wrapped}, wrapped
	}
	return result, applyResult{}, nil
}

func (h *OperationHandler) classifyApplyResult(
	existing, result *unstructured.Unstructured,
	existingResourceVersion string,
	dryRun bool,
	action scoutv1.ResourceApplyResult_Action,
) (scoutv1.ApplyManifestResponse_Status, scoutv1.ResourceApplyResult_Action) {
	if existingResourceVersion == "" || result.GetResourceVersion() != existingResourceVersion {
		return scoutv1.ApplyManifestResponse_SUCCESS, action
	}
	if dryRun && !objectsContentEqual(existing, result) {
		return scoutv1.ApplyManifestResponse_SUCCESS, action
	}
	message := "Resource unchanged (idempotent apply)"
	if dryRun {
		message = "Resource unchanged (dry-run content comparison)"
	}
	h.logger.TypedDebug(logpkg.LogTypeKubernetes, message)
	return scoutv1.ApplyManifestResponse_UNCHANGED, scoutv1.ResourceApplyResult_UNCHANGED
}

// selectResourceInterface returns the namespaced or cluster-scoped dynamic
// resource interface for the given GVR. Shared by applyResource (SSA/UPDATE)
// and PatchResource so the namespaced-vs-cluster-scoped selection cannot drift.
func selectResourceInterface(
	client dynamic.Interface,
	gvr schema.GroupVersionResource,
	namespace string,
) dynamic.ResourceInterface {
	if namespace != "" {
		return client.Resource(gvr).Namespace(namespace)
	}
	return client.Resource(gvr)
}

// getGVRFromResource resolves a document's GroupVersionResource from its
// apiVersion + kind. Group and version come from the manifest — a
// non-preferred version applies as written — and only the plural resource name
// is looked up, by the Kind within its group (ClusterManager.ResolveKindContext).
// A Kind no tier knows is an error: a guessed plural used to send a CRD reusing
// a built-in Kind into the built-in resource, and an irregular plural nowhere.
func (h *OperationHandler) getGVRFromResource(ctx context.Context, clusterID string, resource *unstructured.Unstructured) (schema.GroupVersionResource, error) {
	apiVersion := resource.GetAPIVersion()
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return schema.GroupVersionResource{}, fmt.Errorf("invalid apiVersion %s: %w", apiVersion, err)
	}
	plural, err := h.clusterManager.ResolveKindContext(ctx, clusterID, gv.Group, resource.GetKind())
	if err != nil {
		// The caller gave up (resolution waits on the request ctx).
		if ctxErr := ctx.Err(); ctxErr != nil {
			return schema.GroupVersionResource{}, ctxErr
		}
		return schema.GroupVersionResource{}, err
	}
	return gv.WithResource(plural), nil
}

// convertToProtoStruct converts an unstructured object map to a protobuf Struct.
// The map is already JSON-compatible (unstructured.Unstructured.Object), so
// structpb.NewStruct handles it directly. Returns nil only for a nil input.
//
// Wired into the PatchResource handler (patch_resource.go) to populate
// PatchResourceResponse.object. The existing ApplyManifest path does NOT call
// this helper (fillLegacyFields leaves response.object nil), so implementing it
// is not a behaviour change for existing apply clients.
func (h *OperationHandler) convertToProtoStruct(data map[string]interface{}) (*structpb.Struct, error) {
	if data == nil {
		return nil, nil
	}
	s, err := structpb.NewStruct(data)
	if err != nil {
		return nil, fmt.Errorf("failed to convert object to proto struct: %w", err)
	}
	return s, nil
}

// managerMessageRe extracts the owning field-manager name from the message of
// one cause of an apiserver SSA conflict, such as:
//
//	conflict with "kubectl-external" using v1
//
// BEST-EFFORT only: apimachinery's metav1.StatusCause exposes no
// structured Manager field, so the name is parsed from the free-text message.
// Returns "" on no match — and an empty manager NEVER changes a result status.
var managerMessageRe = regexp.MustCompile(`conflict with "([^"]+)"`)

// parseManagerFromMessage best-effort extracts the conflicting field-manager
// name from a conflict error message. Returns "" when no name can be parsed.
// This value is purely informational and must never gate status.
func parseManagerFromMessage(msg string) string {
	m := managerMessageRe.FindStringSubmatch(msg)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

// buildConflicts extracts STRICT field_path (Details.Causes[].Field) and
// BEST-EFFORT manager (parsed from the cause's own Message, each field may have
// another owner; "" on miss) from a conflict error. Returns nil when the error is not a *StatusError carrying
// Details. HARD INVARIANT: this is purely descriptive — callers keep
// status=FAILED regardless of whether a manager parsed (an empty manager can
// never flip FAILED→SUCCESS).
func buildConflicts(err error) []*scoutv1.FieldConflict {
	var se *errors.StatusError
	if !stderrors.As(err, &se) || se.ErrStatus.Details == nil {
		return nil
	}
	out := make([]*scoutv1.FieldConflict, 0, len(se.ErrStatus.Details.Causes))
	for _, c := range se.ErrStatus.Details.Causes {
		out = append(out, &scoutv1.FieldConflict{
			FieldPath: c.Field,                            // STRICT
			Manager:   parseManagerFromMessage(c.Message), // BEST-EFFORT, "" allowed
		})
	}
	return out
}

// buildFieldCauses copies Details.Causes of a validation error (Invalid /
// BadRequest) into FieldCause entries. nil when the error carries no causes.
func buildFieldCauses(err error) []*scoutv1.FieldCause {
	var se *errors.StatusError
	if !stderrors.As(err, &se) || se.ErrStatus.Details == nil || len(se.ErrStatus.Details.Causes) == 0 {
		return nil
	}
	out := make([]*scoutv1.FieldCause, 0, len(se.ErrStatus.Details.Causes))
	for _, c := range se.ErrStatus.Details.Causes {
		out = append(out, &scoutv1.FieldCause{
			Field:   c.Field,
			Message: c.Message,
			Type:    string(c.Type),
		})
	}
	return out
}

// applyResourceWithResult applies a single resource and returns ResourceApplyResult.
// This is a wrapper around applyResource that captures results in proto format.
//
// The second return value carries the typed error ONLY for UPDATE-mode failures
// (S1): UPDATE is a single-resource full-PUT primitive whose errors must surface
// as gRPC status codes (optimistic-lock conflict → Aborted, missing-RV →
// InvalidArgument) rather than being swallowed into a FAILED response. For the
// SSA path it is always nil — a force=false conflict stays a normal FAILED
// response carrying conflicts[] (S2), so SSA best-effort multi-doc aggregation is
// unchanged.
func (h *OperationHandler) applyResourceWithResult(
	ctx context.Context,
	clusterID string,
	client dynamic.Interface,
	resource *unstructured.Unstructured,
	fieldManager string,
	dryRun bool,
	force bool,
	mode scoutv1.ApplyMode,
	fromExport bool,
	documentIndex int,
) (*scoutv1.ResourceApplyResult, error) {
	return h.documentResult(ctx, resource, mode, documentIndex, func(ctx context.Context) (applyResult, error) {
		return h.applyResource(ctx, clusterID, client, resource, fieldManager, dryRun, force, mode, fromExport)
	})
}

// documentResult runs apply for one document and words the outcome.
func (h *OperationHandler) documentResult(
	ctx context.Context,
	resource *unstructured.Unstructured,
	mode scoutv1.ApplyMode,
	documentIndex int,
	apply func(ctx context.Context) (applyResult, error),
) (*scoutv1.ResourceApplyResult, error) {
	result := &scoutv1.ResourceApplyResult{
		DocumentIndex: int32(documentIndex),
		ApiVersion:    resource.GetAPIVersion(),
		Kind:          resource.GetKind(),
		Name:          resource.GetName(),
		Namespace:     resource.GetNamespace(),
	}

	// This document's own collector: the warnings of its requests, and only
	// its, land on its result — on a FAILED one too (apply_warnings.go).
	warnings := &warningCollector{}
	var applyRes applyResult
	err := secretTextError(resource) // deploy_manifest.go
	if err != nil {
		applyRes.Err = err
	} else {
		applyRes, err = apply(withWarningCollector(ctx, warnings))
	}
	result.Warnings, result.WarningsOmitted = warnings.result()
	result.Preview = applyRes.Preview
	if err != nil {
		fillFailedApplyResult(result, applyRes, err)

		h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"document_index": documentIndex,
			"kind":           resource.GetKind(),
			"name":           resource.GetName(),
			"namespace":      resource.GetNamespace(),
			"status":         "FAILED",
			"action":         result.Action.String(),
			"error":          err.Error(),
		}).Warn("Failed to apply resource in multi-doc manifest")

		// UPDATE-mode (S1): surface the typed error so the service maps it to a
		// gRPC status code. SSA force=false conflicts return nil here (handled as a
		// normal FAILED response with conflicts[]).
		if mode == scoutv1.ApplyMode_UPDATE {
			return result, applyRes.Err
		}
		return result, nil
	}

	// Map status and action
	result.Status = applyRes.Status
	result.ResourceVersion = applyRes.ResourceVersion
	result.Action = applyRes.Action

	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"document_index":   documentIndex,
		"kind":             resource.GetKind(),
		"name":             resource.GetName(),
		"namespace":        resource.GetNamespace(),
		"status":           result.Status.String(),
		"action":           result.Action.String(),
		"resource_version": result.ResourceVersion,
	}).Debug("Applied resource in multi-doc manifest")

	return result, nil
}

// fillFailedApplyResult records a document's failure on its result.
func fillFailedApplyResult(result *scoutv1.ResourceApplyResult, applyRes applyResult, err error) {
	result.Status = scoutv1.ApplyManifestResponse_FAILED
	result.ErrorMessage = err.Error()
	result.Action = applyRes.Action // Preserve action (may be UNSPECIFIED, CREATED, or UPDATED)
	// The typed reason, so the client decides on Forbidden /
	// Invalid / NotFound without parsing ErrorMessage. Read from err, not
	// applyRes.Err: the GVR-resolution path returns no applyResult.Err.
	// ReasonForError unwraps (errors.As) and yields "" for errors that
	// carry no status.
	result.Reason = string(errors.ReasonForError(err))

	// Conflict detail: on a force=false SSA conflict, attach the
	// per-field conflict detail to THIS result. The typed *StatusError is read
	// from applyRes.Err BEFORE it was collapsed to the
	// ErrorMessage string above. Status STAYS FAILED regardless — buildConflicts
	// can never flip FAILED→SUCCESS (an empty manager is tolerated).
	if errors.IsConflict(applyRes.Err) {
		result.Conflicts = buildConflicts(applyRes.Err)
	}
	// Per-field causes of a validation refusal, for a form to show
	// next to its fields.
	if errors.IsInvalid(applyRes.Err) || errors.IsBadRequest(applyRes.Err) {
		result.FieldErrors = buildFieldCauses(applyRes.Err)
	}
}

// calculateStatus determines the aggregated status based on counters.
// Uses existing Status enum with new PARTIAL_SUCCESS value.
func (h *OperationHandler) calculateStatus(successful, failed, unchanged, total int32) scoutv1.ApplyManifestResponse_Status {
	if failed == total {
		return scoutv1.ApplyManifestResponse_FAILED
	}
	if failed > 0 {
		return scoutv1.ApplyManifestResponse_PARTIAL_SUCCESS
	}
	if unchanged == total {
		return scoutv1.ApplyManifestResponse_UNCHANGED
	}
	return scoutv1.ApplyManifestResponse_SUCCESS
}

// fillLegacyFields populates legacy response fields from first result.
// This maintains backwards compatibility for single-document manifests.
func (h *OperationHandler) fillLegacyFields(response *scoutv1.ApplyManifestResponse, firstResult *scoutv1.ResourceApplyResult) {
	response.ResourceVersion = firstResult.ResourceVersion
	response.ErrorMessage = firstResult.ErrorMessage
	// Note: object field is not filled (was already nil in current impl)
}

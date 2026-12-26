// deploy.go — ApplyManifest with remove_missing: the manifest is the whole of
// what its manager wants, as `kubectl apply` has it.
//
// A server-side apply removes only what the same manager applied before the
// same way. What it created with a POST or changed with a PUT — the create form,
// the YAML editor, `kubectl apply` — belongs to another entry of
// metadata.managedFields, so a line deleted from the file stayed in the cluster
// and the apply conflicted with its own author.
//
// Moving the ownership first and applying after takes two writes, with a race
// between them and no dry-run of the pair. Here the API server tells, in a
// dry-run, which fields the manifest has and who else holds them; the object is
// then built here (deploy_build.go, core/ownership) and written in one request
// locked by the version it was built from. The same request as a dry-run is the
// preview.
//
// Nothing is lost silently: the preview names every field that goes, a write is
// refused when the object is no longer the one the user was shown, and an object
// that could not be read is not written.
package operations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/ownership"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const (
	// deployAttempts bounds how often a write starts over because somebody else
	// changed the object between our read and our write.
	deployAttempts = 3

	// ReasonPreviewOutdated is the reason of a document not written because the
	// object is no longer the one the user confirmed the preview of.
	ReasonPreviewOutdated = "PreviewOutdated"

	// Paths in one list of a preview: at most this many, fewer in a manifest of
	// many documents, so a response stays well under the message limit.
	maxPreviewPaths      = 200
	minPreviewPaths      = 10
	previewPathsResponse = 4000
)

// absentDigest is the digest of a preview of an object that is not there.
var absentDigest = digestOf("absent")

// deployOptions are one document's part of a remove_missing request.
type deployOptions struct {
	manager   string
	dryRun    bool
	force     bool
	confirmed string // digest of the preview the user agreed to; empty: none
	// fromExport: the manifest lacks what export mode hides, which the user
	// never saw and did not remove.
	fromExport bool
	maxPaths   int
}

// deployOptionsFor returns the options of each document of the request.
func deployOptionsFor(req *scoutv1.ApplyManifestRequest, manager string, documents int) func(index int) deployOptions {
	confirmed := make(map[int32]string, len(req.Confirmed))
	for _, preview := range req.Confirmed {
		confirmed[preview.DocumentIndex] = preview.Digest
	}
	maxPaths := min(maxPreviewPaths, max(minPreviewPaths, previewPathsResponse/max(documents, 1)))
	return func(index int) deployOptions {
		return deployOptions{
			manager: manager, dryRun: req.DryRun, force: req.Force,
			confirmed: confirmed[int32(index)], fromExport: req.FromExport, maxPaths: maxPaths,
		}
	}
}

// repeatedObjects returns an error for every document whose object the manifest
// has more than once: each would remove what the other one wrote.
func repeatedObjects(resources []*unstructured.Unstructured) map[int]error {
	seen := map[string][]int{}
	for i, resource := range resources {
		group := resource.GroupVersionKind().Group
		key := strings.Join([]string{group, resource.GetKind(), resource.GetNamespace(), resource.GetName()}, "\x00")
		seen[key] = append(seen[key], i)
	}
	refused := map[int]error{}
	for _, indexes := range seen {
		if len(indexes) < 2 {
			continue
		}
		first := resources[indexes[0]]
		for _, i := range indexes {
			refused[i] = fmt.Errorf("%s %s is in the manifest %d times: leave one", first.GetKind(), first.GetName(), len(indexes))
		}
	}
	return refused
}

// deployment is one document being written.
type deployment struct {
	deployOptions
	target   dynamic.ResourceInterface
	resource schema.GroupResource
	manifest *unstructured.Unstructured // as the user wrote it
}

// deployResource applies one document with remove_missing.
func (h *OperationHandler) deployResource(
	ctx context.Context,
	clusterID string,
	client dynamic.Interface,
	manifest *unstructured.Unstructured,
	options deployOptions,
) (applyResult, error) {
	gvr, err := h.documentGVR(ctx, clusterID, client, manifest)
	if err != nil {
		return applyResult{}, err
	}
	d := &deployment{
		deployOptions: options,
		target:        selectResourceInterface(client, gvr, manifest.GetNamespace()),
		resource:      gvr.GroupResource(),
		manifest:      manifest,
	}
	h.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
		"gvr":           gvr.String(),
		"namespace":     manifest.GetNamespace(),
		"name":          manifest.GetName(),
		"field_manager": options.manager,
		"dry_run":       options.dryRun,
		"force":         options.force,
	}).Debug("Deploying resource")

	for attempt := 1; ; attempt++ {
		result, err := d.run(ctx)
		var stale *staleObjectError
		if !stderrors.As(err, &stale) {
			return result, err
		}
		if attempt == deployAttempts {
			return result, fmt.Errorf("not written: the object kept changing meanwhile, deploy again: %w", stale.err)
		}
	}
}

// staleObjectError: the object changed since it was read; everything is to be
// worked out again.
type staleObjectError struct{ err error }

func (e *staleObjectError) Error() string { return e.err.Error() }
func (e *staleObjectError) Unwrap() error { return e.err }

func (d *deployment) run(ctx context.Context) (applyResult, error) {
	live, err := d.target.Get(ctx, d.manifest.GetName(), metav1.GetOptions{})
	if errors.IsNotFound(err) {
		return d.create(ctx)
	}
	if err != nil {
		return applyResult{Err: err}, fmt.Errorf("failed to read the object before the write: %w", err)
	}
	return d.update(ctx, live)
}

// create applies a manifest of an object that is not there: nothing to remove.
func (d *deployment) create(ctx context.Context) (applyResult, error) {
	created := applyResult{Action: scoutv1.ResourceApplyResult_CREATED}
	if !d.dryRun && d.confirmed != "" && d.confirmed != absentDigest {
		created.Err = previewOutdated("the object has been deleted since it was shown")
		return created, created.Err
	}
	written := writtenManifest(d.manifest)
	result, err := d.createObject(ctx, written)
	if err != nil {
		created.Err = err
		return created, fmt.Errorf("failed to create resource: %w", err)
	}
	created.Preview = &scoutv1.DeployPreview{Digest: absentDigest}
	ownership.Complete(written.Object, ownership.Fields(result, d.isOwn))
	d.setOverridden(created.Preview, written, result, shapesOf(result))
	created.Status = scoutv1.ApplyManifestResponse_SUCCESS
	created.ResourceVersion = result.GetResourceVersion()
	return created, nil
}

// createObject tries the manifest with an apply, which refuses what a create
// takes and no later deploy would (an item given twice), and writes it with a
// create: an object made meanwhile is not written over unseen.
func (d *deployment) createObject(ctx context.Context, written *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	if d.dryRun {
		return d.dryApply(ctx, written, d.force)
	}
	tried, err := d.dryApply(withoutWarnings(ctx), written, d.force)
	if err != nil {
		return nil, err
	}
	created, err := d.target.Create(ctx, written.DeepCopy(),
		metav1.CreateOptions{FieldManager: d.manager, FieldValidation: applyFieldValidation})
	if errors.IsAlreadyExists(err) {
		return nil, &staleObjectError{err: err}
	}
	if err != nil {
		return nil, err
	}
	return d.recordCreated(ctx, created, ownership.Fields(tried, d.isOwn)), nil
}

// update writes over an object that is there, or previews it.
func (d *deployment) update(ctx context.Context, live *unstructured.Unstructured) (applyResult, error) {
	result := applyResult{Action: scoutv1.ResourceApplyResult_UPDATED}
	fail := func(err error) (applyResult, error) {
		result.Err = err
		return result, fmt.Errorf("failed to apply resource: %w", err)
	}
	written := writtenManifest(d.manifest)
	if d.fromExport {
		restoreHiddenAnnotations(written, live) // a deploy never takes a status away
	}
	annotationDropped := setLastApplied(written, d.manifest, live, d.manager)

	next, err := d.build(ctx, live, written)
	if err != nil {
		return fail(err)
	}
	if next.conflict != nil && !d.dryRun {
		return fail(next.conflict)
	}
	after, err := d.try(ctx, live, &next)
	if err != nil {
		return fail(err)
	}

	shapes := shapesOf(live, after)
	loss := ownership.LossOf(live.Object, after.Object, written.Object, ownership.Fields(live, d.isOwn), shapes)
	if annotationDropped {
		loss.Removed = append(loss.Removed, ownership.Render(lastAppliedPath))
	}
	digest := objectDigest(live, written, shapes, loss)
	result.Preview = d.previewOf(loss, digest)
	d.setOverridden(result.Preview, written, after, shapes, loss.Changed...)
	unchanged := objectsContentEqual(live, after)

	switch {
	case d.dryRun:
		kept := d.kept(ctx, live, after, written, shapes)
		kept = append(kept, d.stillThere(live, after, next)...)
		result.Preview.KeptFields = keptFields(kept, d.maxPaths)
		if next.conflict != nil {
			return fail(next.conflict)
		}
	case !unchanged && !d.isConfirmed(digest, loss):
		result.Err = d.unconfirmed()
		return result, result.Err
	case !unchanged || next.takesOver:
		if after, err = d.replace(ctx, live, next.object, false); err != nil {
			return fail(err)
		}
		// A webhook may answer a write otherwise than its dry-run.
		d.setOverridden(result.Preview, written, after, shapes, loss.Changed...)
	}
	result.Status = scoutv1.ApplyManifestResponse_SUCCESS
	if unchanged {
		result.Status = scoutv1.ApplyManifestResponse_UNCHANGED
		result.Action = scoutv1.ResourceApplyResult_UNCHANGED
	}
	result.ResourceVersion = after.GetResourceVersion()
	return result, nil
}

// try is the dry-run of the write; next.object is the one the API server takes.
func (d *deployment) try(ctx context.Context, live *unstructured.Unstructured, next *built) (*unstructured.Unstructured, error) {
	after, err := d.replace(ctx, live, next.object, true)
	if !errors.IsInvalid(err) || next.gentler == nil {
		return after, err
	}
	gentler, again := d.replace(ctx, live, next.gentler, true)
	if again != nil {
		return nil, err
	}
	next.object = next.gentler
	return gentler, nil
}

// isConfirmed says the user agreed to this write. A caller that confirmed
// nothing has agreed to no loss.
func (d *deployment) isConfirmed(digest string, loss ownership.Loss) bool {
	if d.confirmed == digest {
		return true
	}
	return d.confirmed == "" && len(loss.Removed) == 0 && len(loss.Lists) == 0 && loss.Replicas == nil
}

// unconfirmed is the error of a write isConfirmed says no to.
func (d *deployment) unconfirmed() error {
	if d.confirmed == "" {
		return previewOutdated("it would lose fields that were not shown")
	}
	return previewOutdated("the object has changed since it was shown")
}

func previewOutdated(why string) error {
	return &errors.StatusError{ErrStatus: metav1.Status{
		Status:  metav1.StatusFailure,
		Reason:  ReasonPreviewOutdated,
		Message: "not written: " + why + ". Deploy again to see what it changes now",
	}}
}

// objectDigest identifies what the user is shown: everything the write removes,
// and the object it writes over — another one by the same name, or a field of
// the manifest somebody has changed or removed meanwhile, is not what was
// confirmed. What the manifest does not have changes all the time and does not
// count. The digest is of values, a Secret's too: it goes to the caller only,
// who read the object with their own permissions, and into no log.
func objectDigest(live, written *unstructured.Unstructured, shapes ownership.Shapes, loss ownership.Loss) string {
	return digestOf(live.GetUID(), shapes.Shown(live.Object, written.Object), loss.Removed, loss.Lists, loss.Replicas)
}

func digestOf(parts ...any) string {
	data, _ := json.Marshal(parts) // what JSON gave
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func (d *deployment) previewOf(loss ownership.Loss, digest string) *scoutv1.DeployPreview {
	preview := &scoutv1.DeployPreview{Digest: digest}
	preview.RemovedFields, preview.RemovedOmitted = firstPaths(loss.Removed, d.maxPaths)
	for i, list := range loss.Lists {
		if i == d.maxPaths {
			preview.RemovedOmitted += int32(len(loss.Lists) - i)
			break
		}
		preview.ChangedLists = append(preview.ChangedLists,
			&scoutv1.ListChange{Path: list.Path, From: int32(list.From), To: int32(list.To)})
	}
	if loss.Replicas != nil {
		preview.Replicas = &scoutv1.ReplicasChange{From: loss.Replicas.From, To: loss.Replicas.To}
	}
	return preview
}

func (d *deployment) setOverridden(
	preview *scoutv1.DeployPreview, written, after *unstructured.Unstructured, shapes ownership.Shapes, changed ...string,
) {
	paths := append(ownership.Overridden(written.Object, after.Object, shapes), changed...)
	slices.Sort(paths)
	preview.OverriddenFields, preview.OverriddenOmitted = firstPaths(slices.Compact(paths), d.maxPaths)
}

func firstPaths(paths []string, limit int) ([]string, int32) {
	if len(paths) <= limit {
		return paths, 0
	}
	return paths[:limit], int32(len(paths) - limit)
}

func keptFields(kept []ownership.Kept, limit int) []*scoutv1.KeptFields {
	out := make([]*scoutv1.KeptFields, 0, len(kept))
	for _, fields := range kept {
		paths, _ := firstPaths(fields.Paths, limit)
		out = append(out, &scoutv1.KeptFields{Manager: fields.Manager, Count: int32(len(fields.Paths)), Paths: paths})
	}
	return out
}

// kept lists what stays of the object though the manifest lacks it. Trying the
// manifest alone tells the fields that matter from the defaults their owner
// happened to send; some objects refuse it (a bound claim cannot lose its
// volume), and then the owners' records have to do.
func (d *deployment) kept(
	ctx context.Context, live, after, written *unstructured.Unstructured, shapes ownership.Shapes,
) []ownership.Kept {
	bare := written.DeepCopy()
	metadata, _ := bare.Object["metadata"].(map[string]any)
	current, _ := after.Object["metadata"].(map[string]any)
	for _, name := range []string{
		"uid", "creationTimestamp", "generation", "deletionTimestamp", "deletionGracePeriodSeconds", "managedFields",
	} {
		if v, ok := current[name]; ok && metadata != nil {
			metadata[name] = runtime.DeepCopyJSONValue(v)
		}
	}
	if status, ok := after.Object["status"]; ok {
		bare.Object["status"] = runtime.DeepCopyJSONValue(status)
	}
	var alone map[string]any
	if tried, err := d.replace(withoutWarnings(ctx), live, bare, true); err == nil {
		alone = tried.Object
	}
	return ownership.KeptBy(after, alone, written.Object, d.manager, shapes)
}

// stillThere are the lines the manifest dropped that the cluster keeps, under
// our own name.
func (d *deployment) stillThere(live, after *unstructured.Unstructured, next built) []ownership.Kept {
	paths := ownership.StillThere(live, after, next.own, next.keep)
	if len(paths) == 0 {
		return nil
	}
	return []ownership.Kept{{Manager: d.manager, Paths: paths}}
}

func shapesOf(objects ...*unstructured.Unstructured) ownership.Shapes {
	sets := make([]*fieldpath.Set, 0, len(objects))
	for _, object := range objects {
		sets = append(sets, allFields(object))
	}
	return ownership.ShapesOf(sets...)
}

func allFields(object *unstructured.Unstructured) *fieldpath.Set {
	return ownership.Fields(object, func(metav1.ManagedFieldsEntry) bool { return true })
}

// withoutWarnings drops the API server's warnings of a request whose object is
// not the one to be written.
func withoutWarnings(ctx context.Context) context.Context {
	return withWarningCollector(ctx, &warningCollector{})
}

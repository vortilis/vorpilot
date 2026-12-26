// deploy_build.go — the object a deploy (deploy.go) writes: what the cluster has,
// less what we wrote before and the manifest no longer has, with the manifest
// over it, and the record of who holds which field.
package operations

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"

	"vortilis.com/vorpilot/internal/core/ownership"
	"vortilis.com/vorpilot/internal/core/yamltext"
)

// built is the object to write and what is known about it.
type built struct {
	object *unstructured.Unstructured
	// gentler is the object with the blocks we wrote into left in place, less
	// our fields: for when the API server refuses the first one. A pod whose
	// memory request came from a LimitRange cannot lose the block it is in. nil
	// when it is the same.
	gentler *unstructured.Unstructured
	// conflict: without force, the fields of the manifest other managers hold.
	// The object is then what force would write, for the preview.
	conflict error
	// takesOver: fields of the manifest change hands — an action of the UI wrote
	// them, nobody is recorded for them, or force takes them from another
	// manager. Worth a write even when no value changes: otherwise a later
	// deploy could not remove them, or would conflict again.
	takesOver bool
	// own is what we wrote before, keep what stays of it or is of others.
	own, keep *fieldpath.Set
}

// recorded is what the managed fields say about the manifest in the object.
type recorded struct {
	manifest *fieldpath.Set // the fields the manifest has
	owners   []metav1.ManagedFieldsEntry
}

// build works the object out. written is completed with the key fields of its
// list items the manifest leaves to their defaults.
func (d *deployment) build(ctx context.Context, live, written *unstructured.Unstructured) (built, error) {
	out := built{conflict: d.versionConflict(live)}
	record, conflict, err := d.record(ctx, live, written)
	if err != nil {
		return built{}, err
	}
	if conflict != nil {
		out.conflict = conflict
	}

	others := &unstructured.Unstructured{Object: map[string]any{"apiVersion": live.GetAPIVersion(), "kind": live.GetKind()}}
	others.SetManagedFields(record.owners)
	out.keep = allFields(others).Union(record.manifest)
	out.own = ownership.WithoutStatus(ownership.Fields(live, d.isOwn))
	entry, err := d.ownEntry(record.manifest, written.GetAPIVersion())
	if err != nil {
		return built{}, err
	}
	types := ownership.TypesOf(live)
	assemble := func(blocks bool) *unstructured.Unstructured {
		surplus := slices.DeleteFunc(ownership.Surplus(out.own, out.keep, blocks), func(path fieldpath.Path) bool {
			return ownership.IsFilled(live.Object, out.own, types, path)
		})
		base := live.DeepCopy()
		ownership.Remove(base.Object, surplus)
		if isBuiltin(written) {
			dropOldStrategy(base, written, out.keep)
		}
		object := &unstructured.Unstructured{
			Object: ownership.Merge(base.Object, written.Object, allFields(live), record.manifest, types),
		}
		object.SetManagedFields(append(slices.Clone(record.owners), entry))
		return object
	}
	out.object = assemble(true)
	if gentler := assemble(false); !equality.Semantic.DeepEqual(gentler.Object, out.object.Object) {
		out.gentler = gentler
	}

	before := slices.DeleteFunc(live.GetManagedFields(), d.isOwn)
	out.takesOver = !ownership.SameOwners(before, record.owners) || ownership.Unheld(record.manifest, out.own, allFields(others))
	return out, nil
}

// record asks the API server, in a dry-run of an apply, which fields the
// manifest has and whose they are, and completes the manifest.
func (d *deployment) record(
	ctx context.Context, live, written *unstructured.Unstructured,
) (recorded, error, error) {
	var conflict error
	ctx = withoutWarnings(ctx) // of an object nobody will write
	merged, err := d.dryApply(ctx, written, d.force)
	if errors.IsConflict(err) && !d.force {
		conflict = conflictWithOthers(err, d.manager)
		merged, err = d.dryApply(ctx, written, true)
	}
	if errors.IsInvalid(err) && len(live.GetManagedFields()) > 0 && d.completeAlone(live, written) {
		// Fields of one choice: the server's merge still has our emptyDir next to
		// the configMap that takes its place, and is refused. The object's own
		// record has to do; what is new the server records at the write.
		record, err := d.recordOf(live, written)
		return record, conflict, err
	}
	if err != nil {
		return recorded{}, nil, err
	}
	applied := ownership.Fields(merged, func(e metav1.ManagedFieldsEntry) bool {
		return d.isOwn(e) && e.Operation == metav1.ManagedFieldsOperationApply
	})
	ownership.Complete(written.Object, applied)
	owners, err := d.othersAfter(merged, written)
	return recorded{manifest: applied, owners: owners}, conflict, err
}

// completeAlone completes the manifest without the API server; false when a
// custom resource leaves a key field to a default only its schema knows.
func (d *deployment) completeAlone(live, written *unstructured.Unstructured) bool {
	if isBuiltin(written) {
		return ownership.CompletePorts(written.Object, shapesOf(live))
	}
	completed := written.DeepCopy()
	return ownership.CompletePorts(completed.Object, shapesOf(live)) &&
		equality.Semantic.DeepEqual(completed.Object, written.Object)
}

// recordOf reads the same from the object as it is.
func (d *deployment) recordOf(live, written *unstructured.Unstructured) (recorded, error) {
	manifest := fieldpath.NewSet()
	for path := range allFields(live).All() {
		if _, ok := ownership.Lookup(written.Object, path); ok {
			manifest.Insert(path.Copy())
		}
	}
	owners, err := d.othersAfter(live, written)
	return recorded{manifest: manifest, owners: owners}, err
}

// dryApply is a server-side apply as a dry-run.
func (d *deployment) dryApply(ctx context.Context, written *unstructured.Unstructured, force bool) (*unstructured.Unstructured, error) {
	data, err := json.Marshal(written)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal resource: %w", err)
	}
	return d.target.Patch(ctx, written.GetName(), types.ApplyPatchType, yamltext.EscapeJSON(data),
		buildApplyPatchOptions(d.manager, true, force))
}

// isOwn accepts what this manager wrote, in any way of writing.
func (d *deployment) isOwn(e metav1.ManagedFieldsEntry) bool {
	return e.Manager == d.manager && e.Subresource == ""
}

// ownEntry records the manifest's fields as ours, in one entry and as an
// update, as `kubectl apply` does: `kubectl apply --server-side` takes such an
// entry over from an object with kubectl's annotation. An entry of an apply it
// would leave there, and with it the lines dropped since.
func (d *deployment) ownEntry(fields *fieldpath.Set, apiVersion string) (metav1.ManagedFieldsEntry, error) {
	raw, err := fields.ToJSON()
	if err != nil {
		return metav1.ManagedFieldsEntry{}, fmt.Errorf("failed to write the owners of the fields: %w", err)
	}
	now := metav1.NewTime(time.Now())
	return metav1.ManagedFieldsEntry{
		Manager: d.manager, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: apiVersion,
		Time: &now, FieldsType: "FieldsV1", FieldsV1: metav1.NewFieldsV1(string(raw)),
	}, nil
}

// recordCreated makes the record of a new object name the manifest's fields as
// ours. A create records as sent what the API server filled in, `resources: {}`
// and the pull policy among it, and the next deploy would take these for lines
// the manifest dropped. The object is there: when others keep writing to it, or
// the record cannot be written, it stays as a create leaves it.
func (d *deployment) recordCreated(
	ctx context.Context, created *unstructured.Unstructured, manifest *fieldpath.Set,
) *unstructured.Unstructured {
	entry, err := d.ownEntry(manifest, created.GetAPIVersion())
	if err != nil {
		return created
	}
	ctx = withoutWarnings(ctx) // the create had them
	for range deployAttempts {
		patch, err := json.Marshal([]patchOperation{
			{Op: "replace", Path: "/metadata/resourceVersion", Value: created.GetResourceVersion()},
			{Op: "replace", Path: "/metadata/managedFields", Value: append(
				slices.DeleteFunc(created.GetManagedFields(), d.isOwn), entry)},
		})
		if err != nil {
			return created
		}
		recorded, err := d.target.Patch(ctx, created.GetName(), types.JSONPatchType, patch,
			metav1.PatchOptions{FieldManager: d.manager})
		if err == nil {
			return recorded
		}
		if !errors.IsConflict(err) {
			return created
		}
		if created, err = d.reread(ctx, created); err != nil {
			return created
		}
	}
	return created
}

// reread returns the object as it is now, or the one given when it cannot be
// read or another one has taken its name.
func (d *deployment) reread(ctx context.Context, object *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	now, err := d.target.Get(ctx, object.GetName(), metav1.GetOptions{})
	if err != nil {
		return object, err
	}
	if now.GetUID() != object.GetUID() {
		return object, stderrors.New("another object by the same name")
	}
	return now, nil
}

// othersAfter are the entries of the other managers, the manifest's fields no
// longer shared with the actions of the UI: a value that came from Set env is
// the file's once the file has it, and goes with its line.
func (d *deployment) othersAfter(object, written *unstructured.Unstructured) ([]metav1.ManagedFieldsEntry, error) {
	inManifest := func(path fieldpath.Path) bool {
		_, ok := ownership.Lookup(written.Object, path)
		return ok
	}
	var entries []metav1.ManagedFieldsEntry
	for _, entry := range object.GetManagedFields() {
		if d.isOwn(entry) {
			continue
		}
		if isAction(entry.Manager) && entry.Manager != d.manager && entry.Subresource != "status" {
			left, any, err := ownership.WithoutFields(entry, inManifest)
			if err != nil {
				return nil, fmt.Errorf("failed to write the owners of the fields: %w", err)
			}
			if !any {
				continue
			}
			entry = left
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func isAction(manager string) bool {
	return manager == ActionFieldManager || manager == legacyActionFieldManager
}

// dropOldStrategy takes the details of a rolling update out of a workload the
// manifest gives another strategy, unless somebody holds them. They are mostly
// defaults without an owner, and the API server refuses them there; `kubectl
// apply` drops them the same way.
func dropOldStrategy(base, written *unstructured.Unstructured, keep *fieldpath.Set) {
	const details = "rollingUpdate"
	for _, name := range []string{"strategy", "updateStrategy"} {
		strategy, _, _ := unstructured.NestedMap(written.Object, "spec", name)
		_, set := strategy[details]
		kind, _ := strategy["type"].(string)
		path := fieldpath.MakePathOrDie("spec", name, details)
		if !set && kind != "" && kind != "RollingUpdate" && !ownership.Covers(keep, path) {
			ownership.Remove(base.Object, []fieldpath.Path{path})
		}
	}
}

// versionConflict: a manifest with a resourceVersion is of that version, unless
// force says otherwise.
func (d *deployment) versionConflict(live *unstructured.Unstructured) error {
	version := d.manifest.GetResourceVersion()
	if version == "" || d.force || version == live.GetResourceVersion() {
		return nil
	}
	return errors.NewConflict(d.resource, live.GetName(),
		stderrors.New("the object has been modified since the manifest was read"))
}

// conflictWithOthers returns the conflict without the fields we wrote
// ourselves another way; nil when nothing else is left.
func conflictWithOthers(err error, manager string) error {
	var status *errors.StatusError
	if !stderrors.As(err, &status) || status.ErrStatus.Details == nil {
		return err
	}
	var causes []metav1.StatusCause
	var fields []string
	for _, cause := range status.ErrStatus.Details.Causes {
		if parseManagerFromMessage(cause.Message) != manager {
			causes = append(causes, cause)
			fields = append(fields, fmt.Sprintf("%s: %s", cause.Field, cause.Message))
		}
	}
	if len(causes) == 0 && len(status.ErrStatus.Details.Causes) > 0 {
		return nil
	}
	others := *status.ErrStatus.DeepCopy()
	others.Details.Causes = causes
	if len(fields) > 0 {
		others.Message = "other managers hold fields of the manifest: " + strings.Join(fields, "; ")
	}
	return &errors.StatusError{ErrStatus: others}
}

// replace writes body over live, or tries to, in one request. It is a patch
// and not a PUT: some kinds are created by a PUT of an object deleted
// meanwhile, and an apply needs the permission to patch only.
func (d *deployment) replace(
	ctx context.Context, live, body *unstructured.Unstructured, dryRun bool,
) (*unstructured.Unstructured, error) {
	body = body.DeepCopy()
	body.SetResourceVersion(live.GetResourceVersion())
	patch, err := json.Marshal(replaceOperations(live.Object, body.Object))
	if err != nil {
		return nil, fmt.Errorf("failed to marshal resource: %w", err)
	}
	options := metav1.PatchOptions{FieldManager: d.manager, FieldValidation: applyFieldValidation}
	if dryRun {
		options.DryRun = []string{metav1.DryRunAll}
	}
	result, err := d.target.Patch(ctx, live.GetName(), types.JSONPatchType, patch, options)
	if errors.IsConflict(err) || errors.IsNotFound(err) {
		return nil, &staleObjectError{err: err}
	}
	return result, err
}

type patchOperation struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"` // null in a "remove", which has none
}

// replaceOperations replace the object part by part: replacing the root is not
// something the JSON Patch of every API server version can do.
func replaceOperations(from, to map[string]any) []patchOperation {
	names := make([]string, 0, len(from)+len(to))
	for name := range from {
		names = append(names, name)
	}
	for name := range to {
		names = append(names, name)
	}
	slices.Sort(names)
	var operations []patchOperation
	for _, name := range slices.Compact(names) {
		if name == "apiVersion" || name == "kind" {
			continue
		}
		path := "/" + escapeJSONPointer(name)
		value, stays := to[name]
		switch _, there := from[name]; {
		case !stays:
			operations = append(operations, patchOperation{Op: "remove", Path: path})
		case there:
			operations = append(operations, patchOperation{Op: "replace", Path: path, Value: value})
		default:
			operations = append(operations, patchOperation{Op: "add", Path: path, Value: value})
		}
	}
	return operations
}

// manifest_diff.go: what an operation deletes, as the Helm 4 SDK decides it,
// for the preview to say before anything is applied.
//
// An upgrade or a rollback deletes the objects of the revision it starts from
// that the new manifest lacks, matched by group, kind, namespace and name
// (objectKey: a new API version is an update). It reads each live first: one
// that is gone is skipped, and so is one whose live object is annotated
// helm.sh/resource-policy: keep (exactly; a keep in the old manifest alone
// does not count) or that it cannot read.
//
// An uninstall deletes every object of the latest revision its manifest does
// not keep (case and spaces aside); live, it skips one that is gone or not the
// release's own (labels and annotations Helm stamps), and leaves one it cannot
// read. Only the objects whose delete takes more with it (cascade.go) are read
// live for it: the others are listed as the manifest has them.
//
// The preview runs under the caller's identity, as the operation will: an
// object that cannot be read here is not deleted there, and is listed as
// unreadable, with nothing counted for it. An API that serves no metadata-only
// answer is read whole instead, as Helm reads it.
package helm

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// Labels and annotations Helm stamps on what it installs, which an
// uninstall checks before it deletes an object.
const (
	labelManagedBy           = "app.kubernetes.io/managed-by"
	managedByHelm            = "Helm"
	annotationReleaseName    = "meta.helm.sh/release-name"
	annotationReleaseNSValue = "meta.helm.sh/release-namespace"
)

// removal is one object an operation would delete: where it lives and its
// resource as the manifest names it.
type removal struct {
	object    ManifestObject
	namespace string // "" when cluster-scoped
	gvr       schema.GroupVersionResource
}

// resource is the removal as the UI shows it.
func (rm removal) resource() *scoutv1.HelmResource {
	return &scoutv1.HelmResource{
		ApiVersion: rm.object.APIVersion, Kind: rm.object.Kind, Name: rm.object.Name, Namespace: rm.namespace,
		Source: rm.object.Source, Subchart: rm.object.Subchart, ResourceType: resourceKey(rm.gvr),
	}
}

// removedFrom are the objects of base that target lacks, by objectKey, in
// base's order; namespace is the release's.
func (r *Reader) removedFrom(ctx context.Context, base, target []ManifestObject, namespace string) []removal {
	kept := map[string]bool{}
	for _, object := range target {
		_, namespaced := r.resourceOf(ctx, object)
		kept[objectKey(object, namespaceOf(object, namespaced, namespace))] = true
	}
	var out []removal
	for _, object := range base {
		gvr, namespaced := r.resourceOf(ctx, object)
		objectNamespace := namespaceOf(object, namespaced, namespace)
		if !kept[objectKey(object, objectNamespace)] {
			out = append(out, removal{object: object, namespace: objectNamespace, gvr: gvr})
		}
	}
	return out
}

// Removals is what an upgrade or a rollback from base to target, of a
// release in namespace, deletes (file comment), with what goes with each.
func (r *Reader) Removals(ctx context.Context, namespace string, base, target []ManifestObject) []*scoutv1.HelmRemovedObject {
	candidates := r.removedFrom(ctx, base, target, namespace)
	results := make([]*scoutv1.HelmRemovedObject, len(candidates))
	r.parallel(len(candidates), func(i int) {
		rm := candidates[i]
		live, err := r.readLive(ctx, rm)
		switch {
		case apierrors.IsNotFound(err):
			return // gone: nothing to delete
		case err != nil:
			results[i] = &scoutv1.HelmRemovedObject{Resource: rm.resource(), Unreadable: true}
			return
		case live.Annotations[ResourcePolicyAnnotation] == ResourcePolicyKeep:
			return // kept by the live object's policy
		}
		out := &scoutv1.HelmRemovedObject{Resource: rm.resource()}
		r.cascade(ctx, out, rm, namespace)
		results[i] = out
	})
	return compactRemovals(results)
}

// UpgradeRemovals is what upgrading a release of namespace from base to
// manifest (a rendered one) deletes; none without a base (Helm then refuses
// the upgrade).
func (r *Reader) UpgradeRemovals(ctx context.Context, namespace string, base UpgradeBase, manifest string) []*scoutv1.HelmRemovedObject {
	if !base.OK() {
		return nil
	}
	return r.Removals(ctx, namespace, SplitManifest(base.Release.Manifest), SplitManifest(manifest))
}

// UpgradeBaseOrLatest reads, once for an upgrade preview, release name's
// upgrade base and the record the preview compares against (its chart
// defaults, the permissions it needs): the base's, the latest's when there
// is no base.
func (r *Reader) UpgradeBaseOrLatest(ctx context.Context, namespace, name string) (UpgradeBase, *Release, error) {
	base, err := r.UpgradeBase(ctx, namespace, name)
	if err != nil {
		return base, nil, err
	}
	if base.OK() {
		return base, base.Release, nil
	}
	_, latest, err := r.record(ctx, namespace, name, 0)
	return base, latest, err
}

// UninstallRemovals is what uninstalling release name in namespace, whose
// latest manifest has objects, deletes (file comment).
func (r *Reader) UninstallRemovals(ctx context.Context, name, namespace string, objects []ManifestObject) []*scoutv1.HelmRemovedObject {
	var candidates []removal
	for _, object := range objects {
		if object.Keep {
			continue
		}
		gvr, namespaced := r.resourceOf(ctx, object)
		candidates = append(candidates, removal{object: object, namespace: namespaceOf(object, namespaced, namespace), gvr: gvr})
	}
	results := make([]*scoutv1.HelmRemovedObject, len(candidates))
	r.parallel(len(candidates), func(i int) {
		rm := candidates[i]
		out := &scoutv1.HelmRemovedObject{Resource: rm.resource()}
		results[i] = out
		if !cascades(rm) {
			return
		}
		live, err := r.readLive(ctx, rm)
		switch {
		case apierrors.IsNotFound(err):
			results[i] = nil
			return
		case err != nil:
			out.Unreadable = true
			return
		case !ownedBy(live, name, namespace):
			results[i] = nil // not the release's: Helm leaves it
			return
		}
		r.cascade(ctx, out, rm, namespace)
	})
	return compactRemovals(results)
}

// readLive GETs the object's metadata at the version the cluster serves. An
// API that cannot answer with metadata alone (406: some aggregated APIs) is
// read whole, as Helm reads it — a refusal to read is what leaves an object,
// a format the API lacks is not.
func (r *Reader) readLive(ctx context.Context, rm removal) (*metav1.PartialObjectMetadata, error) {
	if rm.gvr.Resource == "" || r.resolver == nil {
		return nil, errUnresolved
	}
	served, err := r.resolver.ParseGVRContext(ctx, r.clusterID, resourceKey(rm.gvr))
	if err != nil {
		return nil, err
	}
	client := r.meta.Resource(served)
	var live *metav1.PartialObjectMetadata
	if rm.namespace != "" {
		live, err = client.Namespace(rm.namespace).Get(ctx, rm.object.Name, metav1.GetOptions{})
	} else {
		live, err = client.Get(ctx, rm.object.Name, metav1.GetOptions{})
	}
	if !apierrors.IsNotAcceptable(err) || r.dyn == nil {
		return live, err
	}
	whole := r.dyn.Resource(served)
	var object *unstructured.Unstructured
	if rm.namespace != "" {
		object, err = whole.Namespace(rm.namespace).Get(ctx, rm.object.Name, metav1.GetOptions{})
	} else {
		object, err = whole.Get(ctx, rm.object.Name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, err
	}
	return &metav1.PartialObjectMetadata{
		TypeMeta: metav1.TypeMeta{APIVersion: object.GetAPIVersion(), Kind: object.GetKind()},
		ObjectMeta: metav1.ObjectMeta{
			Name: object.GetName(), Namespace: object.GetNamespace(),
			Labels: object.GetLabels(), Annotations: object.GetAnnotations(),
		},
	}, nil
}

// ownedBy: the live object carries the labels and annotations Helm stamps on
// release name in namespace.
func ownedBy(live *metav1.PartialObjectMetadata, name, namespace string) bool {
	return live.Labels[labelManagedBy] == managedByHelm &&
		live.Annotations[annotationReleaseName] == name && live.Annotations[annotationReleaseNSValue] == namespace
}

// compactRemovals drops the skipped (nil) entries, keeping the order.
func compactRemovals(results []*scoutv1.HelmRemovedObject) []*scoutv1.HelmRemovedObject {
	out := results[:0]
	for _, result := range results {
		if result != nil {
			out = append(out, result)
		}
	}
	return out
}

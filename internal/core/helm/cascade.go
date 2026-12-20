// cascade.go: what deleting an object takes with it, for the preview to say
// before an operation deletes it (manifest_diff.go).
//
//   - A CustomResourceDefinition takes every object of its kind. They are
//     counted with a metadata list of one object at the version the cluster
//     serves (from discovery, by the CRD's name "<plural>.<group>": a release's
//     record may name an older one); the API server's remainingItemCount
//     makes the count exact, its absence one bounded page and past it a lower
//     bound. "0" only when the list is empty: any refusal, a 404 included (the
//     CRD is there, so the version or name is wrong), is unknown.
//   - A Namespace takes everything in it: its pods and claims are counted
//     the same way.
//   - A PersistentVolumeClaim takes its volume and the data when the bound
//     volume's reclaim policy is Delete; the volume may be unreadable to the
//     caller (cluster-scoped), then the claim's StorageClass says (an unset
//     policy is Delete), and when neither can be read the volume may go.
package helm

import (
	"context"
	"errors"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// cascadeListLimit bounds one count: beyond it the count is a lower bound
// unless the API server says how many remain.
const cascadeListLimit = 500

const apiextensionsGroup = "apiextensions.k8s.io"

var claimsGVR = schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}

// errUnresolved: the cluster serves no resource for the object's kind.
var errUnresolved = errors.New("the object's resource is not served")

// cascades: deleting the object takes more with it.
func cascades(rm removal) bool {
	return isCRD(rm.object) || isCore(rm.object, "Namespace") || isCore(rm.object, "PersistentVolumeClaim")
}

func isCRD(object ManifestObject) bool {
	return object.Kind == "CustomResourceDefinition" && strings.HasPrefix(object.APIVersion, apiextensionsGroup+"/")
}

// isCore: object is kind of the core group (apiVersion "v1").
func isCore(object ManifestObject, kind string) bool {
	return object.Kind == kind && object.APIVersion == "v1"
}

// cascade fills out with what deleting rm takes, a removal of a release in
// releaseNamespace.
func (r *Reader) cascade(ctx context.Context, out *scoutv1.HelmRemovedObject, rm removal, releaseNamespace string) {
	switch {
	case isCRD(rm.object):
		count, atLeast, err := r.countCRDObjects(ctx, rm.object.Name)
		out.CrdObjects, out.CrdObjectsAtLeast, out.CrdObjectsUnknown = count, atLeast, err != nil
	case isCore(rm.object, "Namespace"):
		out.ReleaseNamespace = rm.object.Name == releaseNamespace
		pods, _, podsErr := r.count(ctx, podsGVR, rm.object.Name)
		claims, _, claimsErr := r.count(ctx, claimsGVR, rm.object.Name)
		out.NamespacePods, out.NamespacePvcs = pods, claims
		out.NamespaceUnknown = podsErr != nil || claimsErr != nil
	case isCore(rm.object, "PersistentVolumeClaim"):
		out.VolumeLoss = r.volumeLoss(ctx, rm.namespace, rm.object.Name)
	}
}

// countCRDObjects counts the objects of the CRD named "<plural>.<group>".
func (r *Reader) countCRDObjects(ctx context.Context, name string) (int32, bool, error) {
	plural, group, ok := strings.Cut(name, ".")
	if !ok || r.resolver == nil {
		return 0, false, errUnresolved
	}
	gvr, err := r.resolver.ParseGVRContext(ctx, r.clusterID, group+"."+plural)
	if err != nil {
		return 0, false, err
	}
	return r.count(ctx, gvr, "")
}

// count counts the objects of gvr in namespace ("" all). One object is asked
// for first: the API server's remainingItemCount (or no next page) makes the
// count exact for almost no data. When the server says neither, one bounded
// page is read, and past it the count is a lower bound.
func (r *Reader) count(ctx context.Context, gvr schema.GroupVersionResource, namespace string) (int32, bool, error) {
	client := r.meta.Resource(gvr).Namespace(namespace)
	list, err := client.List(ctx, metav1.ListOptions{Limit: 1})
	if err != nil {
		return 0, false, err
	}
	if list.RemainingItemCount == nil && list.Continue != "" {
		if list, err = client.List(ctx, metav1.ListOptions{Limit: cascadeListLimit}); err != nil {
			return 0, false, err
		}
	}
	count := int64(len(list.Items))
	switch {
	case list.RemainingItemCount != nil:
		count += *list.RemainingItemCount
	case list.Continue != "":
		return int32(count), true, nil
	}
	return int32(min(count, int64(^uint32(0)>>1))), false, nil
}

// volumeLoss is what deleting the claim does to its volume.
func (r *Reader) volumeLoss(ctx context.Context, namespace, name string) scoutv1.HelmVolumeLoss {
	claim, err := r.core.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_MAY_DELETE
	}
	if claim.Spec.VolumeName == "" {
		return scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_UNSPECIFIED // nothing bound, no data
	}
	if volume, err := r.core.CoreV1().PersistentVolumes().Get(ctx, claim.Spec.VolumeName, metav1.GetOptions{}); err == nil {
		return lossOf(volume.Spec.PersistentVolumeReclaimPolicy == corev1.PersistentVolumeReclaimDelete)
	}
	if claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName == "" {
		return scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_MAY_DELETE
	}
	class, err := r.core.StorageV1().StorageClasses().Get(ctx, *claim.Spec.StorageClassName, metav1.GetOptions{})
	if err != nil {
		return scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_MAY_DELETE
	}
	return lossOf(class.ReclaimPolicy == nil || *class.ReclaimPolicy == corev1.PersistentVolumeReclaimDelete)
}

func lossOf(deletes bool) scoutv1.HelmVolumeLoss {
	if deletes {
		return scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_DELETES
	}
	return scoutv1.HelmVolumeLoss_HELM_VOLUME_LOSS_UNSPECIFIED
}

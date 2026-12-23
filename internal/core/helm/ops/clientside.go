// clientside.go dry-runs one object of a client-side applied release the way
// Helm 4's upgrade will send it (Client.Update without server-side apply,
// createPatch): an object the cluster lacks is created; an existing one is
// patched from its original to the new one. The original is the object of the
// upgrade base's manifest; for one the base did not hold Helm adopts the live
// object (existingResourceConflict) with the new object itself as the
// original, so its patch only brings the live object to the new one and never
// removes a field. Kinds of Kubernetes' own scheme (the API extensions
// included) get a three-way strategic merge patch against the live object, a
// field the new manifest drops removed (tcpSocket: null); any other kind, and
// a v1beta1 CRD, a JSON merge patch from the original. Helm sends the create
// and the patch without a field validation directive (the server's default
// drops an unknown field with a warning), and so does the dry run.
package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	jsonpatch "github.com/evanphx/json-patch/v5"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextv1beta1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/client-go/dynamic"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
)

// objectKey matches an object of the new manifest with the base's, as Helm's
// ResourceList.Get does: group, kind, namespace and name (not the version).
type objectKey struct{ group, kind, namespace, name string }

func keyOf(mapping *meta.RESTMapping, object *unstructured.Unstructured) objectKey {
	gvk := mapping.GroupVersionKind
	return objectKey{group: gvk.Group, kind: gvk.Kind, namespace: object.GetNamespace(), name: object.GetName()}
}

// baseObjects indexes the objects of the upgrade base's manifest, namespaced
// ones without a namespace in namespace; of two with one key the first counts,
// as Helm's ResourceList.Get finds it. A kind the cluster no longer serves is
// left out: no new object can match it, and a base on an unserved API is
// refused before the preview (the API mapping).
func baseObjects(mapper meta.RESTMapper, namespace, base string) (map[objectKey]map[string]any, error) {
	objects, err := manifestObjects(base)
	if err != nil {
		return nil, fmt.Errorf("upgrade base: %w", err)
	}
	out := map[objectKey]map[string]any{}
	for _, fields := range objects {
		object := &unstructured.Unstructured{Object: fields}
		if len(fields) == 0 || object.GetKind() == "" {
			continue
		}
		gvk := object.GroupVersionKind()
		mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			continue
		}
		if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
			defaultNamespace(object, namespace)
		}
		if key := keyOf(mapping, object); out[key] == nil {
			out[key] = object.Object
		}
	}
	return out, nil
}

// patchClientSide dry-runs what Helm will send for object (the file's comment).
func patchClientSide(ctx context.Context, target dynamic.ResourceInterface, object *unstructured.Unstructured,
	mapping *meta.RESTMapping, originals map[objectKey]map[string]any) error {
	name := object.GetName()
	current, err := target.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = target.Create(ctx, object, metav1.CreateOptions{
			DryRun: []string{metav1.DryRunAll}, FieldManager: helmFieldManager,
		})
		return err
	}
	if err != nil {
		return err
	}
	original, ok := originals[keyOf(mapping, object)]
	if !ok {
		original = object.Object // adopted: the new object is its own original
	}
	patch, patchType, err := clientSidePatch(mapping.GroupVersionKind, original, object.Object, current.Object)
	if err != nil {
		return err
	}
	if len(patch) == 0 || string(patch) == "{}" {
		return nil // Helm sends nothing either
	}
	_, err = target.Patch(ctx, name, patchType, patch, metav1.PatchOptions{
		DryRun: []string{metav1.DryRunAll}, FieldManager: helmFieldManager,
	})
	return err
}

// nativeScheme is Helm's kubernetesNativeScheme: Kubernetes' own kinds and the
// API extensions — the kinds it patches with a strategic merge.
var nativeScheme = sync.OnceValue(func() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	_ = apiextv1beta1.AddToScheme(s)
	_ = apiextv1.AddToScheme(s)
	return s
})

// clientSidePatch is Helm's createPatch for an object of kind gvk: original
// (the base's), target (the new manifest's) and current (the live object).
func clientSidePatch(gvk schema.GroupVersionKind, original, target, current map[string]any) ([]byte, types.PatchType, error) {
	oldData, err := json.Marshal(original)
	if err != nil {
		return nil, "", err
	}
	newData, err := json.Marshal(target)
	if err != nil {
		return nil, "", err
	}
	typed, err := nativeScheme().New(gvk)
	v1beta1CRD := gvk == apiextv1beta1.SchemeGroupVersion.WithKind("CustomResourceDefinition")
	if err != nil || v1beta1CRD {
		patch, err := jsonpatch.CreateMergePatch(oldData, newData)
		return patch, types.MergePatchType, err
	}
	currentData, err := json.Marshal(current)
	if err != nil {
		return nil, "", err
	}
	patchMeta, err := strategicpatch.NewPatchMetaFromStruct(typed)
	if err != nil {
		return nil, "", fmt.Errorf("patch metadata of %s: %w", gvk.Kind, err)
	}
	patch, err := strategicpatch.CreateThreeWayMergePatch(oldData, newData, currentData, patchMeta, true)
	return patch, types.StrategicMergePatchType, err
}

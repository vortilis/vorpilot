// dryrun.go has the API server dry-run a rendered upgrade, object by object,
// with the caller's credentials: what admission, validation, immutable fields
// and permissions would say to it. Helm's own "server" dry run renders and
// looks up but sends no write, and its kube client's dry-run option is
// ignored on the client-side apply path (releases installed by Helm 3) while
// deletions are real — so the preview does not go through it.
//
// Each manifest object — a list's items, never the list, as Helm applies
// them — is sent with dryRun=All the way Helm will send it:
//   - a server-side applied release: a server-side apply under Helm's field
//     manager, with strict field validation as Helm applies, forced — forcing
//     keeps field ownership conflicts from hiding the answers that matter;
//   - a client-side applied release (Helm 3's, and Helm 4's upgrades of it):
//     the patch Helm computes from the object's original (the upgrade base's;
//     for an object the base lacks, the new one: Helm adopts it), the new one
//     and the live one (clientside.go), or a create when the object does not
//     exist yet. A server-side apply would keep a field the
//     new manifest drops — the client-side owner holds it — so an upgrade that
//     replaces one field of a "one of" by another (a probe's tcpSocket by
//     httpGet) would read as refused although Helm's patch removes the old one.
//
// Nothing is deleted: objects the new manifest drops are covered by the
// permission review instead.
//
// Helm deletes a hook's object from the previous run first when the hook's
// delete policy says before-hook-creation (the default), then creates it —
// or, for a server-side applied release, applies it. So each hook object is
// sent as a dry-run create: the API server validates it before it looks for
// an existing object, so AlreadyExists means it is valid. An existing object
// the hook does not replace is dry-run applied for a server-side release (Helm
// patches it) and reported for a client-side one (Helm's create fails).
package ops

import (
	"context"
	"encoding/json"
	"fmt"

	"helm.sh/helm/v4/pkg/kube"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"vortilis.com/vorpilot/internal/core/helm"
)

// helmFieldManager is the field manager the Helm CLI applies with. Scout's own
// writes through the SDK carry it too (init below): the SDK would otherwise
// name the running binary, and a release installed or upgraded here would own
// its fields under another manager than a later `helm upgrade` — whose
// server-side apply then fails on conflicts. The previews dry-run under it.
const helmFieldManager = "helm"

func init() { kube.ManagedFieldsManager = helmFieldManager }

// DryRunApply returns, per object of manifest and of hooks, what the API
// server refused ("Kind name: message"); empty when it accepted all of them.
// serverSide: the release is server-side applied, hooks included. base: the
// manifest of the release's upgrade base (the revision Helm builds its current
// objects from), the originals of a client-side release's patches; empty when
// there is none.
func DryRunApply(ctx context.Context, config *rest.Config, namespace, base, manifest string, hooks []helm.Hook, serverSide bool) ([]string, error) {
	getter := newRESTGetter(config, namespace)
	mapper, err := getter.ToRESTMapper()
	if err != nil {
		return nil, err
	}
	client, err := dynamic.NewForConfig(rest.CopyConfig(config))
	if err != nil {
		return nil, err
	}
	return dryRunApply(ctx, client, mapper, namespace, base, manifest, hooks, serverSide)
}

func dryRunApply(ctx context.Context, client dynamic.Interface, mapper meta.RESTMapper, namespace, base, manifest string, hooks []helm.Hook, serverSide bool) ([]string, error) {
	var refused []string
	force := true
	apply := func(target dynamic.ResourceInterface, object *unstructured.Unstructured, _ *meta.RESTMapping) error {
		body, err := json.Marshal(object.Object)
		if err != nil {
			return err
		}
		_, err = target.Patch(ctx, object.GetName(), types.ApplyPatchType, body, metav1.PatchOptions{
			DryRun: []string{metav1.DryRunAll}, FieldManager: helmFieldManager, Force: &force, FieldValidation: "Strict",
		})
		return err
	}
	send := apply
	// A hook object is created: strictly for a server-side release, as Helm
	// applies it; with no field validation directive for a client-side one,
	// as Helm's create (the server's default drops an unknown field with a
	// warning).
	createOptions := dryRun()
	if !serverSide {
		createOptions.FieldValidation = ""
	}
	if !serverSide {
		originals, err := baseObjects(mapper, namespace, base)
		if err != nil {
			return nil, err
		}
		send = func(target dynamic.ResourceInterface, object *unstructured.Unstructured, mapping *meta.RESTMapping) error {
			return patchClientSide(ctx, target, object, mapping, originals)
		}
	}
	if err := eachObject(mapper, client, namespace, manifest, &refused, send); err != nil {
		return nil, err
	}
	for _, hook := range hooks {
		create := func(target dynamic.ResourceInterface, object *unstructured.Unstructured, mapping *meta.RESTMapping) error {
			_, err := target.Create(ctx, object, createOptions)
			if !apierrors.IsAlreadyExists(err) {
				return err
			}
			switch {
			case replacesItsObject(hook):
				return nil // deleted before it is created again
			case serverSide:
				return apply(target, object, mapping) // Helm patches the existing object
			}
			return fmt.Errorf("exists, and the hook's delete policy does not replace it: Helm will fail to create it")
		}
		if err := eachObject(mapper, client, namespace, hook.Manifest, &refused, create); err != nil {
			return nil, err
		}
	}
	return refused, nil
}

// sender sends one object to its resource.
type sender func(target dynamic.ResourceInterface, object *unstructured.Unstructured, mapping *meta.RESTMapping) error

// eachObject sends every object of manifest — a list's items in its place,
// as Helm applies them — through send at its resource (a namespaced one
// without a namespace in namespace), adding what is refused.
func eachObject(mapper meta.RESTMapper, client dynamic.Interface, namespace, manifest string, refused *[]string, send sender) error {
	objects, err := manifestObjects(manifest)
	if err != nil {
		return err
	}
	for _, object := range objects {
		sendObject(mapper, client, namespace, object, refused, send)
	}
	return nil
}

// manifestObjects are a manifest's objects, a list's items in its place.
func manifestObjects(manifest string) ([]map[string]any, error) {
	var out []map[string]any
	for _, doc := range helm.SplitDocuments(manifest) {
		// A plain map of our own, read through Unstructured's getters only.
		var fields map[string]any
		if err := yaml.Unmarshal([]byte(doc), &fields); err != nil {
			return nil, fmt.Errorf("rendered manifest: %w", err)
		}
		out = append(out, documentObjects(fields)...)
	}
	return out, nil
}

// documentObjects are a document's objects: itself, or a list's items.
func documentObjects(fields map[string]any) []map[string]any {
	items, _ := fields["items"].([]any)
	kind, _ := fields["kind"].(string)
	if !helm.IsListKind(kind, len(items)) {
		return []map[string]any{fields}
	}
	var out []map[string]any
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			out = append(out, object)
		}
	}
	return out
}

// sendObject sends one object (eachObject), adding what is refused.
func sendObject(mapper meta.RESTMapper, client dynamic.Interface, namespace string, fields map[string]any, refused *[]string, send sender) {
	object := &unstructured.Unstructured{Object: fields}
	if len(fields) == 0 || object.GetKind() == "" {
		return
	}
	gvk := object.GroupVersionKind()
	label := object.GetKind() + " " + object.GetName()
	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		*refused = append(*refused, fmt.Sprintf("%s: the cluster does not serve %s", label, gvk.GroupVersion().WithKind(gvk.Kind)))
		return
	}
	resource := client.Resource(mapping.Resource)
	var target dynamic.ResourceInterface = resource
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		defaultNamespace(object, namespace)
		target = resource.Namespace(object.GetNamespace())
	}
	if err := send(target, object, mapping); err != nil {
		*refused = append(*refused, label+": "+err.Error())
	}
}

// defaultNamespace gives a namespaced object without one the release's, as
// Helm's builder does.
func defaultNamespace(object *unstructured.Unstructured, namespace string) {
	if object.GetNamespace() == "" {
		if metadata, ok := object.Object["metadata"].(map[string]any); ok {
			metadata["namespace"] = namespace
		}
	}
}

// replacesItsObject: Helm deletes the previous run's object before creating
// the hook's — before-hook-creation, also the policy of a hook naming none.
func replacesItsObject(hook helm.Hook) bool {
	if len(hook.DeletePolicies) == 0 {
		return true
	}
	for _, policy := range hook.DeletePolicies {
		if policy == "before-hook-creation" {
			return true
		}
	}
	return false
}

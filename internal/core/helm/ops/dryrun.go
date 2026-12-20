// dryrun.go has the API server dry-run a rendered upgrade, object by object,
// with the caller's credentials: what admission, validation, immutable fields
// and permissions would say to it. Helm's own "server" dry run renders and
// looks up but sends no write, and its kube client's dry-run option is
// ignored on the client-side apply path (releases installed by Helm 3) while
// deletions are real — so the preview does not go through it.
//
// Each manifest object — a list's items, never the list, as Helm applies
// them — is sent as a server-side apply with dryRun=All under
// Helm's field manager, with strict field validation as Helm applies, forced: a dry run changes nothing, and forcing keeps
// field ownership conflicts (normal for client-side applied releases) from
// hiding the answers that matter. Nothing is deleted: objects the new manifest
// drops are covered by the permission review instead.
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
// serverSide: the release is server-side applied, hooks included.
func DryRunApply(ctx context.Context, config *rest.Config, namespace, manifest string, hooks []helm.Hook, serverSide bool) ([]string, error) {
	getter := newRESTGetter(config, namespace)
	mapper, err := getter.ToRESTMapper()
	if err != nil {
		return nil, err
	}
	client, err := dynamic.NewForConfig(rest.CopyConfig(config))
	if err != nil {
		return nil, err
	}
	return dryRunApply(ctx, client, mapper, namespace, manifest, hooks, serverSide)
}

func dryRunApply(ctx context.Context, client dynamic.Interface, mapper meta.RESTMapper, namespace, manifest string, hooks []helm.Hook, serverSide bool) ([]string, error) {
	var refused []string
	force := true
	apply := func(target dynamic.ResourceInterface, fields map[string]any, name string) error {
		body, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		_, err = target.Patch(ctx, name, types.ApplyPatchType, body, metav1.PatchOptions{
			DryRun: []string{metav1.DryRunAll}, FieldManager: helmFieldManager, Force: &force, FieldValidation: "Strict",
		})
		return err
	}
	if err := eachObject(mapper, client, namespace, manifest, &refused, apply); err != nil {
		return nil, err
	}
	for _, hook := range hooks {
		create := func(target dynamic.ResourceInterface, fields map[string]any, name string) error {
			_, err := target.Create(ctx, &unstructured.Unstructured{Object: fields}, dryRun())
			if !apierrors.IsAlreadyExists(err) {
				return err
			}
			switch {
			case replacesItsObject(hook):
				return nil // deleted before it is created again
			case serverSide:
				return apply(target, fields, name) // Helm patches the existing object
			}
			return fmt.Errorf("exists, and the hook's delete policy does not replace it: Helm will fail to create it")
		}
		if err := eachObject(mapper, client, namespace, hook.Manifest, &refused, create); err != nil {
			return nil, err
		}
	}
	return refused, nil
}

// sender sends one object's fields to its resource.
type sender func(target dynamic.ResourceInterface, fields map[string]any, name string) error

// eachObject sends every object of manifest — a list's items in its place,
// as Helm applies them — through send at its resource (a namespaced one
// without a namespace in namespace), adding what is refused.
func eachObject(mapper meta.RESTMapper, client dynamic.Interface, namespace, manifest string, refused *[]string, send sender) error {
	for _, doc := range helm.SplitDocuments(manifest) {
		// A plain map of our own, read through Unstructured's getters only.
		var fields map[string]any
		if err := yaml.Unmarshal([]byte(doc), &fields); err != nil {
			return fmt.Errorf("rendered manifest: %w", err)
		}
		for _, object := range documentObjects(fields) {
			sendObject(mapper, client, namespace, object, refused, send)
		}
	}
	return nil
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
		objectNamespace := object.GetNamespace()
		if objectNamespace == "" {
			objectNamespace = namespace
			if metadata, ok := fields["metadata"].(map[string]any); ok {
				metadata["namespace"] = namespace
			}
		}
		target = resource.Namespace(objectNamespace)
	}
	if err := send(target, fields, object.GetName()); err != nil {
		*refused = append(*refused, label+": "+err.Error())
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

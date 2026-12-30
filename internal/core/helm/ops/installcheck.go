// installcheck.go has the API server check a rendered install object by
// object, with the caller's credentials, before anything is created — what
// `helm install` would run into:
//
//   - the namespace: missing and not to be created is a refusal; to be
//     created, it is dry-run created (which checks the right to), and the
//     objects inside it are left to the permission review — none can be
//     dry-run in a namespace that does not exist yet;
//   - each definition in crds/ is dry-run applied server-side, as Helm applies
//     it — over one that exists too (a conflict with its other owner is a
//     refusal); each is noted, being cluster-wide;
//   - each object and hook object is dry-run created, with strict field
//     validation as Helm applies. A release object that exists already and is
//     not this release's (Helm's managed-by label and meta.helm.sh
//     annotations) is a refusal: Helm will not install over it; an existing
//     hook object its hook does not replace is dry-run applied over. Objects
//     named by generateName are skipped (a new name every time). Custom
//     resources of the chart's own definitions, and bindings to a role the
//     chart itself creates, cannot be checked before what they need exists:
//     they are noted and left to the permission review.
package ops

import (
	"context"
	"encoding/json"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"vortilis.com/vorpilot/internal/core/helm"
)

var (
	namespacesResource = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}
	crdsResource       = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}
)

// InstallTarget is what an install creates, as the preview rendered it.
type InstallTarget struct {
	Namespace       string
	Release         string
	Manifest        string
	Hooks           []helm.Hook
	CRDs            []helm.CRD
	CreateNamespace bool
}

// InstallCheck is what the API server said of an install's objects.
type InstallCheck struct {
	// Refused: "Kind name: reason" for what the install would fail on.
	Refused []string
	// Notes: what could not be checked yet, or what Helm leaves alone.
	Notes []string
	// NamespaceMissing: the namespace does not exist yet.
	NamespaceMissing bool
}

// CheckInstall checks target with config, the caller's credentials.
func CheckInstall(ctx context.Context, config *rest.Config, target InstallTarget) (InstallCheck, error) {
	mapper, err := newRESTGetter(config, target.Namespace).ToRESTMapper()
	if err != nil {
		return InstallCheck{}, err
	}
	client, err := dynamic.NewForConfig(rest.CopyConfig(config))
	if err != nil {
		return InstallCheck{}, err
	}
	return checkInstall(ctx, client, mapper, target)
}

func checkInstall(ctx context.Context, client dynamic.Interface, mapper meta.RESTMapper, target InstallTarget) (InstallCheck, error) {
	c := &installChecker{ctx: ctx, client: client, mapper: mapper, target: target, notedKinds: map[string]bool{}}
	if err := c.namespace(); err != nil {
		return InstallCheck{}, err
	}
	c.crds()
	c.roles = rolesOf(target.Manifest, target.Namespace)
	if err := c.objects(target.Manifest, false); err != nil {
		return InstallCheck{}, err
	}
	for _, hook := range target.Hooks {
		if err := c.objects(hook.Manifest, true); err != nil {
			return InstallCheck{}, err
		}
	}
	return c.result, nil
}

type installChecker struct {
	ctx        context.Context
	client     dynamic.Interface
	mapper     meta.RESTMapper
	target     InstallTarget
	roles      map[string]bool // "Role/<ns>/<name>" and "ClusterRole/<name>" the chart creates
	notedKinds map[string]bool
	result     InstallCheck
}

func (c *installChecker) refuse(label, reason string) {
	c.result.Refused = append(c.result.Refused, label+": "+reason)
}

func (c *installChecker) note(text string) { c.result.Notes = append(c.result.Notes, text) }

// dryRun is a dry-run create as Helm's apply would be checked: Helm's field
// manager and strict field validation (Helm applies with it, so a misspelled
// field fails the install).
func dryRun() metav1.CreateOptions {
	return metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}, FieldManager: helmFieldManager, FieldValidation: "Strict"}
}

// applyDryRun dry-runs a server-side apply of object, as an install applies
// over what exists (CRDs, hook objects): Helm's field manager, not forced (a
// field another manager owns is a conflict, as it would be), strict fields.
func (c *installChecker) applyDryRun(target dynamic.ResourceInterface, object *unstructured.Unstructured) error {
	body, err := json.Marshal(object.Object)
	if err != nil {
		return err
	}
	force := false
	_, err = target.Patch(c.ctx, object.GetName(), types.ApplyPatchType, body, metav1.PatchOptions{
		DryRun: []string{metav1.DryRunAll}, FieldManager: helmFieldManager, Force: &force, FieldValidation: "Strict",
	})
	return err
}

// namespace checks the release namespace exists, or can be created.
func (c *installChecker) namespace() error {
	ns := c.target.Namespace
	_, err := c.client.Resource(namespacesResource).Get(c.ctx, ns, metav1.GetOptions{})
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
	default:
		// Reading namespaces may be refused to users who may work inside one:
		// a refused read says nothing about whether it exists.
		if apierrors.IsForbidden(err) {
			return nil
		}
		return err
	}
	c.result.NamespaceMissing = true
	if !c.target.CreateNamespace {
		c.refuse("Namespace "+ns, "does not exist; choose to create it")
		return nil
	}
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": ns, "labels": map[string]any{"name": ns}},
	}}
	if _, err := c.client.Resource(namespacesResource).Create(c.ctx, object, dryRun()); err != nil {
		c.refuse("Namespace "+ns, err.Error())
		return nil
	}
	c.note(fmt.Sprintf("Namespace %s is created first; the objects inside it are checked by permission only, as they cannot be tried before it exists.", ns))
	return nil
}

// crds dry-run applies the chart's definitions, as Helm applies them before
// anything else — over one that exists too.
func (c *installChecker) crds() {
	target := c.client.Resource(crdsResource)
	for _, crd := range c.target.CRDs {
		label := "CustomResourceDefinition " + crd.Name
		var fields map[string]any
		if err := yaml.Unmarshal([]byte(crd.Manifest), &fields); err != nil {
			c.refuse(label, err.Error())
			continue
		}
		_, err := target.Get(c.ctx, crd.Name, metav1.GetOptions{})
		exists := err == nil
		if err != nil && !apierrors.IsNotFound(err) {
			c.refuse(label, "cannot be read: "+err.Error())
			continue
		}
		if err := c.applyDryRun(target, &unstructured.Unstructured{Object: fields}); err != nil {
			c.refuse(label, err.Error())
			continue
		}
		// Cluster-wide, and left in place by an uninstall: worth saying.
		if exists {
			c.note(fmt.Sprintf("%s exists: the chart's definition is applied over it, for the whole cluster; uninstalling the release leaves it.", label))
		} else {
			c.note(fmt.Sprintf("%s is created first, for the whole cluster; uninstalling the release leaves it.", label))
		}
	}
}

// objects checks every object of manifest, a list's items in its place (as
// Helm creates them); hook objects are recreated by their delete policy, so
// an existing one is no conflict when it replaces it.
func (c *installChecker) objects(manifest string, hooks bool) error {
	for _, doc := range helm.SplitDocuments(manifest) {
		var fields map[string]any
		if err := yaml.Unmarshal([]byte(doc), &fields); err != nil {
			return fmt.Errorf("rendered manifest: %w", err)
		}
		for _, item := range documentObjects(fields) {
			object := &unstructured.Unstructured{Object: item}
			if len(item) == 0 || object.GetKind() == "" {
				continue
			}
			c.object(object, hooks)
		}
	}
	return nil
}

func (c *installChecker) object(object *unstructured.Unstructured, hook bool) {
	label := object.GetKind() + " " + object.GetName()
	target, ok := c.resourceFor(object, label)
	if !ok {
		return
	}
	if object.GetName() == "" && object.GetGenerateName() != "" {
		return // a new name every time: nothing to conflict with (Helm skips it too)
	}
	if !c.free(target, object, label, hook) {
		return
	}
	if role := c.bindsChartRole(object); role != "" {
		c.note(fmt.Sprintf("%s is checked once %s, which this chart creates, exists.", label, role))
		return
	}
	if _, err := target.Create(c.ctx, object, dryRun()); err != nil {
		c.refuse(label, err.Error())
	}
}

// resourceFor is where object goes, false when it cannot be tried: a kind
// the cluster does not serve (refused, unless the chart defines it: noted), or
// a namespace that does not exist yet (the namespace note covers it). An
// object without a namespace gets the release's.
func (c *installChecker) resourceFor(object *unstructured.Unstructured, label string) (dynamic.ResourceInterface, bool) {
	gvk := object.GroupVersionKind()
	mapping, err := c.mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		if _, ours := helm.CRDFor(c.target.CRDs, object.GetAPIVersion(), object.GetKind()); !ours {
			c.refuse(label, fmt.Sprintf("the cluster does not serve %s", gvk.GroupVersion().WithKind(gvk.Kind)))
		} else if !c.notedKinds[gvk.Kind] {
			c.notedKinds[gvk.Kind] = true
			c.note(fmt.Sprintf("%s objects are checked by permission only: their definition comes with this chart.", gvk.Kind))
		}
		return nil, false
	}
	resource := c.client.Resource(mapping.Resource)
	if mapping.Scope.Name() != meta.RESTScopeNameNamespace {
		return resource, true
	}
	ns := object.GetNamespace()
	if ns == "" {
		// A plain map of our own, parsed from the manifest (as in dryrun.go).
		ns = c.target.Namespace
		if metadata, ok := object.Object["metadata"].(map[string]any); ok {
			metadata["namespace"] = ns
		}
	}
	if ns == c.target.Namespace && c.result.NamespaceMissing {
		return nil, false
	}
	return resource.Namespace(ns), true
}

// free reports whether object is still to be created. One that exists is
// checked as Helm meets it: a release object must be this release's (Helm
// will not install over another's); a hook object is deleted first when its
// hook replaces it, else applied over (dry-run here). One that cannot be read
// is refused.
func (c *installChecker) free(target dynamic.ResourceInterface, object *unstructured.Unstructured, label string, hook bool) bool {
	existing, err := target.Get(c.ctx, object.GetName(), metav1.GetOptions{})
	switch {
	case err == nil:
		switch {
		case !hook:
			if !c.ownedByRelease(existing) {
				c.refuse(label, "exists and is not this release's: Helm will not install over it")
			}
		case !c.replacedByHook(object):
			if err := c.applyDryRun(target, object); err != nil {
				c.refuse(label, err.Error())
			}
		}
		return false
	case !apierrors.IsNotFound(err):
		c.refuse(label, "cannot be read: "+err.Error())
		return false
	}
	return true
}

// replacedByHook: the hook object is deleted before it is created again.
func (c *installChecker) replacedByHook(object *unstructured.Unstructured) bool {
	for _, hook := range c.target.Hooks {
		for _, doc := range helm.SplitManifest(hook.Manifest) {
			if doc.Kind == object.GetKind() && doc.Name == object.GetName() {
				return replacesItsObject(hook)
			}
		}
	}
	return false
}

// ownedByRelease: the object carries Helm's ownership marks for this release,
// all three as Helm requires them (the managed-by label and both
// annotations).
func (c *installChecker) ownedByRelease(object *unstructured.Unstructured) bool {
	annotations := object.GetAnnotations()
	return object.GetLabels()["app.kubernetes.io/managed-by"] == "Helm" &&
		annotations["meta.helm.sh/release-name"] == c.target.Release &&
		annotations["meta.helm.sh/release-namespace"] == c.target.Namespace
}

// bindsChartRole names the role a (Cluster)RoleBinding binds when the chart
// creates that role itself; "" otherwise. The API server refuses such a
// binding to a user without bind/escalate until the role exists.
func (c *installChecker) bindsChartRole(object *unstructured.Unstructured) string {
	kind := object.GetKind()
	if kind != "RoleBinding" && kind != "ClusterRoleBinding" {
		return ""
	}
	roleKind, _, _ := unstructured.NestedString(object.Object, "roleRef", "kind")
	roleName, _, _ := unstructured.NestedString(object.Object, "roleRef", "name")
	key := "ClusterRole/" + roleName
	if roleKind == "Role" {
		key = "Role/" + object.GetNamespace() + "/" + roleName
	}
	if c.roles[key] {
		return roleKind + " " + roleName
	}
	return ""
}

// rolesOf are the Roles and ClusterRoles a manifest creates (a Role without
// a namespace lands in the release's).
func rolesOf(manifest, namespace string) map[string]bool {
	out := map[string]bool{}
	for _, object := range helm.SplitManifest(manifest) {
		switch object.Kind {
		case "ClusterRole":
			out["ClusterRole/"+object.Name] = true
		case "Role":
			ns := object.Namespace
			if ns == "" {
				ns = namespace
			}
			out["Role/"+ns+"/"+object.Name] = true
		}
	}
	return out
}

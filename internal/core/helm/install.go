// install.go checks a new release before it is installed, from the release
// records and the rendered chart: whether its name is free — the core's own
// check, as Helm skips its own on a dry run and takes a refused read of the
// history for "free" — and which permissions the install needs that the caller
// lacks:
//   - create (server-side apply: also patch), get, list and watch every object
//     (Helm watches them until ready); the chart's own custom resources by the
//     group and plural their definition names, as the cluster serves none yet;
//   - create, patch, delete, get, list and watch the pre- and post-install
//     hooks' objects;
//   - create, update, get and list the release Secrets;
//   - create and patch the namespace when the install creates it; create,
//     patch, get, list and watch the definitions in crds/ (applied, then
//     waited for).
package helm

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// InstallNameProblem is why release name cannot be installed in namespace,
// "" when the name is free. A read that fails — refused included — is an
// error: an unknown history is not a free name.
func (r *Reader) InstallNameProblem(ctx context.Context, namespace, name string) (string, error) {
	metas, err := r.revisions(ctx, namespace, name)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	latest := metas[0]
	switch status := latest.status; {
	case status == "uninstalled":
		return fmt.Sprintf("an uninstalled release named %s keeps its history in %s: roll it back from its page, or uninstall it without keeping the history first", name, namespace), nil
	case strings.HasPrefix(status, "pending"), status == "uninstalling":
		return fmt.Sprintf("a release named %s in %s is %s: wait for it, or fix it from its page", name, namespace, status), nil
	default:
		return fmt.Sprintf("a release named %s already exists in %s (%s)", name, namespace, status), nil
	}
}

// InstallPlan is what an install creates, for the permission review.
type InstallPlan struct {
	Namespace       string
	Manifest        string
	Hooks           []Hook
	CRDs            []CRD
	CreateNamespace bool
}

// ReviewInstall reviews the permissions plan needs that the caller lacks,
// and whether some could not be reviewed.
func (r *Reader) ReviewInstall(ctx context.Context, plan InstallPlan) ([]*scoutv1.HelmPermissionGap, bool) {
	var needed []permission
	add := func(manifest string, verbs []string) {
		for _, object := range SplitManifest(manifest) {
			gvr, namespaced := r.installResourceOf(ctx, object, plan.CRDs)
			ns := namespaceOf(object, namespaced, plan.Namespace)
			for _, verb := range verbs {
				needed = append(needed, permission{verb, gvr.Group, gvr.Resource, ns})
			}
		}
	}
	// An install applies server-side — objects, hooks, the namespace and the
	// definitions alike — which takes patch besides create; it waits for what
	// it created (get, list, watch), the definitions included.
	add(plan.Manifest, []string{"create", "patch", "get", "list", "watch"})
	for _, hook := range HooksOn(plan.Hooks, InstallHookEvents) {
		add(hook.Manifest, []string{"create", "patch", "delete", "get", "list", "watch"})
	}
	for _, verb := range []string{"create", "update", "get", "list"} {
		needed = append(needed, permission{verb, "", "secrets", plan.Namespace})
	}
	if plan.CreateNamespace {
		needed = append(needed, permission{"create", "", "namespaces", ""}, permission{"patch", "", "namespaces", ""})
	}
	if len(plan.CRDs) > 0 {
		for _, verb := range []string{"create", "patch", "get", "list", "watch"} {
			needed = append(needed, permission{verb, "apiextensions.k8s.io", "customresourcedefinitions", ""})
		}
	}
	return r.review(ctx, needed)
}

// installResourceOf resolves object's resource: from the cluster, else from
// the chart's own definition of its kind.
func (r *Reader) installResourceOf(ctx context.Context, object ManifestObject, crds []CRD) (schema.GroupVersionResource, bool) {
	gvr, namespaced := r.resourceOf(ctx, object)
	if gvr.Resource != "" {
		return gvr, namespaced
	}
	if crd, ok := CRDFor(crds, object.APIVersion, object.Kind); ok {
		return schema.GroupVersionResource{Group: crd.Group, Resource: crd.Plural}, crd.Namespaced
	}
	return gvr, namespaced
}

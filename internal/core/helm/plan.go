// plan.go checks an operation before the user confirms it, from the release
// records alone (no Helm SDK): the permissions it needs that the caller lacks
// (SelfSubjectAccessReview per resource kind, verb and namespace), what an
// uninstall removes and keeps, what a rollback or an uninstall deletes and
// what goes with it (manifest_diff.go, cascade.go), and whether Flux manages
// the release. A mapping of the records (MAP_APIS) touches no object: only
// the records' permissions are reviewed (RecordsGaps), and the caller's
// discovery says which APIs the cluster serves (Discovery).
//
// Needed permissions, as Helm uses them:
//   - rollback: patch and create every object of the target manifest; create
//     and delete the objects of the rollback hooks; create, update and list the
//     release Secrets;
//   - uninstall: delete every object not kept by its resource policy; create
//     and delete the delete hooks' objects; delete and update the release
//     Secrets (update when the history is kept);
//   - values upgrade: as a rollback to the current revision, with the upgrade
//     hooks (the new objects are checked by the preview's server dry run).
package helm

import (
	"context"
	"fmt"
	"sort"
	"strings"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// UpgradeHookEvents are the hook events an upgrade runs.
var UpgradeHookEvents = []string{"pre-upgrade", "post-upgrade"}

// InstallHookEvents are the hook events an install runs.
var InstallHookEvents = []string{"pre-install", "post-install"}

// Hook events an operation runs.
var operationHookEvents = map[scoutv1.HelmOperationKind][]string{
	scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK:  {"pre-rollback", "post-rollback"},
	scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL: {"pre-delete", "post-delete"},
	// An upgrade renders new objects and hooks the plan cannot know: it
	// reviews the current ones; the preview reviews and dry-runs the new.
	scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_VALUES: UpgradeHookEvents,
	scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_CHART:  UpgradeHookEvents,
}

// permission is one review to make.
type permission struct {
	verb, group, resource, namespace string
}

// Plan checks kind on release name in namespace; revision is the rollback
// target (0 for an uninstall).
func (r *Reader) Plan(ctx context.Context, namespace, name string, kind scoutv1.HelmOperationKind, revision int) (*scoutv1.PlanHelmOperationResponse, error) {
	if _, known := operationHookEvents[kind]; !known {
		return nil, fmt.Errorf("%w: unknown operation", ErrInvalidArgument)
	}
	if kind == scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK && revision <= 0 {
		return nil, fmt.Errorf("%w: a rollback needs a revision", ErrInvalidArgument)
	}
	currentMeta, current, err := r.record(ctx, namespace, name, 0)
	if err != nil {
		return nil, err
	}
	resp := &scoutv1.PlanHelmOperationResponse{CurrentRevision: int32(currentMeta.revision)}

	subject := current
	if kind == scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK && revision != currentMeta.revision {
		if _, subject, err = r.record(ctx, namespace, name, revision); err != nil {
			return nil, err
		}
	}

	objects := SplitManifest(subject.Manifest)
	resp.GitopsOwner = fluxOwner(objects)
	var needed []permission
	if kind == scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL {
		for _, object := range objects {
			gvr, namespaced := r.resourceOf(ctx, object)
			objectNamespace := namespaceOf(object, namespaced, namespace)
			resource := &scoutv1.HelmResource{
				ApiVersion: object.APIVersion, Kind: object.Kind, Name: object.Name, Namespace: objectNamespace,
				Source: object.Source, Subchart: object.Subchart, ResourceType: resourceKey(gvr),
			}
			if object.Keep {
				resp.Kept = append(resp.Kept, resource)
				continue
			}
			resp.Removed = append(resp.Removed, resource)
			needed = append(needed, permission{"delete", gvr.Group, gvr.Resource, objectNamespace})
		}
	} else {
		needed = r.applyNeeds(ctx, objects, SplitManifest(current.Manifest), namespace)
	}
	switch kind {
	case scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK:
		// A rollback starts from the latest revision (Helm's rollback.go).
		resp.RemovedObjects = r.Removals(ctx, namespace, SplitManifest(current.Manifest), objects)
	case scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL:
		resp.RemovedObjects = r.UninstallRemovals(ctx, name, namespace, objects)
	}
	needed = append(needed, r.hookNeeds(ctx, subject.Hooks, operationHookEvents[kind], namespace)...)
	for _, verb := range secretVerbs(kind) {
		needed = append(needed, permission{verb, "", "secrets", namespace})
	}
	resp.Denied, resp.PermissionsUnknown = r.review(ctx, needed)
	return resp, nil
}

// ReviewManifest reviews an upgrade of a release of namespace from current
// (the revision Helm upgrades from, its latest when it has none:
// UpgradeBaseOrLatest) to manifest and hooks (a rendered one): the
// permissions applying it and running its upgrade hooks need that the
// caller lacks, and whether some could not be reviewed.
func (r *Reader) ReviewManifest(ctx context.Context, namespace string, current *Release, manifest string, hooks []Hook) ([]*scoutv1.HelmPermissionGap, bool) {
	needed := r.applyNeeds(ctx, SplitManifest(manifest), SplitManifest(current.Manifest), namespace)
	needed = append(needed, r.hookNeeds(ctx, hooks, UpgradeHookEvents, namespace)...)
	for _, verb := range secretVerbs(scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_VALUES) {
		needed = append(needed, permission{verb, "", "secrets", namespace})
	}
	return r.review(ctx, needed)
}

// RecordsGaps reviews what writing release records for kind takes in
// namespace (secretVerbs) and nothing else: an operation that only rewrites
// the records (MAP_APIS) touches no object.
func (r *Reader) RecordsGaps(ctx context.Context, namespace string, kind scoutv1.HelmOperationKind) ([]*scoutv1.HelmPermissionGap, bool) {
	var needed []permission
	for _, verb := range secretVerbs(kind) {
		needed = append(needed, permission{verb, "", "secrets", namespace})
	}
	return r.review(ctx, needed)
}

// Discovery is the caller's discovery client of the cluster: which APIs it
// serves, for a mapping of the release's records (the mapapis package).
func (r *Reader) Discovery() discovery.DiscoveryInterface { return r.core.Discovery() }

// applyNeeds is what applying target over current takes: patch or create
// every target object, read and watch it (Helm reads it before the update
// and the wait watches it), and delete what current has and target lacks.
func (r *Reader) applyNeeds(ctx context.Context, target, current []ManifestObject, namespace string) []permission {
	var needed []permission
	kept := map[string]bool{}
	for _, object := range target {
		gvr, namespaced := r.resourceOf(ctx, object)
		objectNamespace := namespaceOf(object, namespaced, namespace)
		kept[objectKey(object, objectNamespace)] = true
		for _, verb := range []string{"patch", "create", "get", "list", "watch"} {
			needed = append(needed, permission{verb, gvr.Group, gvr.Resource, objectNamespace})
		}
	}
	for _, object := range current {
		gvr, namespaced := r.resourceOf(ctx, object)
		objectNamespace := namespaceOf(object, namespaced, namespace)
		if !kept[objectKey(object, objectNamespace)] {
			needed = append(needed, permission{"delete", gvr.Group, gvr.Resource, objectNamespace})
		}
	}
	return needed
}

// objectKey identifies object as Helm matches objects across manifests —
// group, kind, namespace, name: the same object at a new version of its API
// is updated, not deleted.
func objectKey(object ManifestObject, namespace string) string {
	group := ""
	if gv, err := schema.ParseGroupVersion(object.APIVersion); err == nil {
		group = gv.Group
	}
	return group + "/" + object.Kind + "/" + namespace + "/" + object.Name
}

// secretVerbs are the release records' needs: a new record and the old one
// superseded, and the history trimmed to its limit (delete); an uninstall
// deletes them, or updates them when the history is kept.
func secretVerbs(kind scoutv1.HelmOperationKind) []string {
	if kind == scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL {
		return []string{"delete", "update", "list", "get"}
	}
	return []string{"create", "update", "list", "get", "delete"}
}

// hookNeeds is what running the hooks that fire on events takes: Helm
// creates each of their objects, watches it until ready, and deletes it by
// its policy (before the next creation by default), waiting for the delete.
func (r *Reader) hookNeeds(ctx context.Context, hooks []Hook, events []string, namespace string) []permission {
	var needed []permission
	for _, hook := range hooks {
		if !runsOn(hook, events) {
			continue
		}
		for _, object := range SplitManifest(hook.Manifest) {
			gvr, namespaced := r.resourceOf(ctx, object)
			hookNamespace := namespaceOf(object, namespaced, namespace)
			for _, verb := range []string{"create", "delete", "get", "list", "watch"} {
				needed = append(needed, permission{verb, gvr.Group, gvr.Resource, hookNamespace})
			}
		}
	}
	return needed
}

// UpgradeHooks are the hooks of list an upgrade runs.
func UpgradeHooks(list []Hook) []Hook { return HooksOn(list, UpgradeHookEvents) }

// HooksOn are the hooks of list that fire on one of events.
func HooksOn(list []Hook, events []string) []Hook {
	var out []Hook
	for _, hook := range list {
		if runsOn(hook, events) {
			out = append(out, hook)
		}
	}
	return out
}

func runsOn(hook Hook, events []string) bool {
	for _, event := range hook.Events {
		for _, want := range events {
			if event == want {
				return true
			}
		}
	}
	return false
}

// namespaceOf is where object lives: "" when cluster-scoped, else its own
// namespace or the release's.
func namespaceOf(object ManifestObject, namespaced bool, releaseNamespace string) string {
	if !namespaced {
		return ""
	}
	if object.Namespace != "" {
		return object.Namespace
	}
	return releaseNamespace
}

// fluxOwner names the Flux HelmRelease that manages the objects, if any.
func fluxOwner(objects []ManifestObject) string {
	for _, object := range objects {
		if object.FluxOwner != "" {
			return "Flux HelmRelease " + object.FluxOwner
		}
	}
	return ""
}

// review asks one SelfSubjectAccessReview per distinct permission. A kind the
// cluster does not serve (resource "") cannot be reviewed: it makes the
// answer unknown, as does a review the authorizer could not evaluate.
func (r *Reader) review(ctx context.Context, needed []permission) ([]*scoutv1.HelmPermissionGap, bool) {
	seen := map[permission]bool{}
	unique := make([]permission, 0, len(needed))
	unknown := false
	for _, p := range needed {
		if p.resource == "" {
			unknown = true
			continue
		}
		if !seen[p] {
			seen[p] = true
			unique = append(unique, p)
		}
	}
	allowed := make([]int, len(unique)) // 1 allowed, -1 denied, 0 unknown
	reviews := r.core.AuthorizationV1().SelfSubjectAccessReviews()
	r.parallel(len(unique), func(i int) {
		p := unique[i]
		got, err := reviews.Create(ctx, &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{
				Verb: p.verb, Group: p.group, Resource: p.resource, Namespace: p.namespace,
			}},
		}, metav1.CreateOptions{})
		switch {
		case err != nil || got.Status.EvaluationError != "":
			allowed[i] = 0
		case got.Status.Allowed:
			allowed[i] = 1
		default:
			allowed[i] = -1
		}
	})
	var denied []*scoutv1.HelmPermissionGap
	for i, p := range unique {
		switch allowed[i] {
		case -1:
			denied = append(denied, &scoutv1.HelmPermissionGap{Verb: p.verb, Group: p.group, Resource: p.resource, Namespace: p.namespace})
		case 0:
			unknown = true
		}
	}
	sort.Slice(denied, func(i, j int) bool { return gapKey(denied[i]) < gapKey(denied[j]) })
	return denied, unknown
}

func gapKey(g *scoutv1.HelmPermissionGap) string {
	return strings.Join([]string{g.Namespace, g.Group, g.Resource, g.Verb}, "/")
}

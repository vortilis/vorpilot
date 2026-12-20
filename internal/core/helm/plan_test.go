// plan_test.go pins what an operation's plan asks of the authorizer and what
// it reports: the target manifest's kinds for a rollback, the deleted (not
// kept) ones for an uninstall, Flux ownership, and unknown answers.
package helm

import (
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

const planManifest = `---
# Source: web/templates/deploy.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels:
    helm.toolkit.fluxcd.io/name: web
    helm.toolkit.fluxcd.io/namespace: flux-system
---
# Source: web/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: settings
  annotations:
    helm.sh/resource-policy: Keep
`

// reviewsAnswer makes SelfSubjectAccessReviews deny verb on resource and
// count the reviews.
func reviewsAnswer(t *testing.T, r *Reader, deny func(attrs *authorizationv1.ResourceAttributes) bool, asked *int) {
	t.Helper()
	r.core.(*kubefake.Clientset).PrependReactor("create", "selfsubjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		*asked++
		review.Status.Allowed = !deny(review.Spec.ResourceAttributes)
		return true, review, nil
	})
}

func planFixtures(t *testing.T) []fixture {
	return []fixture{
		{namespace: "apps", name: "web", status: "superseded", revision: 1, record: recordFor(t, "web", "1.0.0", "superseded", planManifest, 1)},
		{namespace: "apps", name: "web", status: "deployed", revision: 2, record: recordFor(t, "web", "1.1.0", "deployed", "", 2)},
	}
}

func TestPlan_RollbackReviewsTheTargetManifest(t *testing.T) {
	r, _ := newTestReader(t, planFixtures(t))
	asked := 0
	reviewsAnswer(t, r, func(a *authorizationv1.ResourceAttributes) bool {
		return a.Resource == "deployments" && a.Verb == "create"
	}, &asked)
	resp, err := r.Plan(t.Context(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, 1)
	if err != nil {
		t.Fatal(err)
	}
	if resp.CurrentRevision != 2 {
		t.Fatalf("current %d", resp.CurrentRevision)
	}
	// deployments, configmaps × patch, create, get, list, watch + secrets × create, update, list, get, delete.
	if asked != 15 {
		t.Fatalf("asked %d reviews", asked)
	}
	if len(resp.Denied) != 1 || resp.Denied[0].Verb != "create" || resp.Denied[0].Resource != "deployments" || resp.Denied[0].Namespace != "apps" {
		t.Fatalf("denied %+v", resp.Denied)
	}
	if resp.GitopsOwner != "Flux HelmRelease flux-system/web" {
		t.Fatalf("gitops %q", resp.GitopsOwner)
	}
	if len(resp.Removed) != 0 || len(resp.Kept) != 0 || resp.PermissionsUnknown {
		t.Fatalf("rollback plan %+v", resp)
	}
}

func TestPlan_UninstallSplitsKeptAndRemoved(t *testing.T) {
	fixtures := []fixture{{namespace: "apps", name: "web", status: "deployed", revision: 1, record: recordFor(t, "web", "1.0.0", "deployed", planManifest, 1)}}
	r, _ := newTestReader(t, fixtures)
	asked := 0
	reviewsAnswer(t, r, func(*authorizationv1.ResourceAttributes) bool { return false }, &asked)
	resp, err := r.Plan(t.Context(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UNINSTALL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Removed) != 1 || resp.Removed[0].Kind != "Deployment" || resp.Removed[0].Namespace != "apps" {
		t.Fatalf("removed %+v", resp.Removed)
	}
	if len(resp.Kept) != 1 || resp.Kept[0].Name != "settings" {
		t.Fatalf("kept %+v", resp.Kept)
	}
	// delete deployments + secrets × delete, update, list, get; the kept ConfigMap is not asked.
	if asked != 5 || len(resp.Denied) != 0 {
		t.Fatalf("asked %d, denied %+v", asked, resp.Denied)
	}
}

func TestPlan_ValuesUpgradeReviewsTheCurrentManifest(t *testing.T) {
	fixtures := []fixture{{namespace: "apps", name: "web", status: "deployed", revision: 1, record: recordFor(t, "web", "1.0.0", "deployed", planManifest, 1)}}
	r, _ := newTestReader(t, fixtures)
	asked := 0
	reviewsAnswer(t, r, func(*authorizationv1.ResourceAttributes) bool { return false }, &asked)
	resp, err := r.Plan(t.Context(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UPGRADE_VALUES, 0)
	if err != nil {
		t.Fatal(err)
	}
	// deployments, configmaps × patch, create, get, list, watch + secrets × create, update, list, get, delete.
	if asked != 15 || resp.CurrentRevision != 1 || len(resp.Denied) != 0 {
		t.Fatalf("asked %d, plan %+v", asked, resp)
	}
}

// upgradeCurrent is apps/web's record an upgrade preview reviews from.
func upgradeCurrent(t *testing.T, r *Reader) *Release {
	t.Helper()
	_, current, err := r.UpgradeBaseOrLatest(t.Context(), "apps", "web")
	if err != nil {
		t.Fatal(err)
	}
	return current
}

func TestReviewManifest_DeletesWhatTheNewManifestDrops(t *testing.T) {
	fixtures := []fixture{{namespace: "apps", name: "web", status: "deployed", revision: 1, record: recordFor(t, "web", "1.0.0", "deployed", planManifest, 1)}}
	r, _ := newTestReader(t, fixtures)
	asked := 0
	reviewsAnswer(t, r, func(a *authorizationv1.ResourceAttributes) bool {
		return a.Verb == "delete" && a.Resource == "deployments" || a.Verb == "create" && a.Resource == "services"
	}, &asked)
	manifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n---\napiVersion: v1\nkind: Service\nmetadata:\n  name: web\n"
	denied, unknown := r.ReviewManifest(t.Context(), "apps", upgradeCurrent(t, r), manifest, nil)
	if unknown {
		t.Fatal("unknown")
	}
	got := map[string]bool{}
	for _, gap := range denied {
		got[gap.Verb+" "+gap.Resource] = true
	}
	if len(denied) != 2 || !got["delete deployments"] || !got["create services"] {
		t.Fatalf("denied %+v", denied)
	}
}

func TestReviewManifest_UpgradeHooksNeedTheirObjects(t *testing.T) {
	fixtures := []fixture{{namespace: "apps", name: "web", status: "deployed", revision: 1, record: recordFor(t, "web", "1.0.0", "deployed", planManifest, 1)}}
	r, _ := newTestReader(t, fixtures)
	asked := 0
	// The manifest keeps every object: a delete can only come from a hook.
	reviewsAnswer(t, r, func(a *authorizationv1.ResourceAttributes) bool {
		return a.Verb == "delete" && a.Resource == "configmaps"
	}, &asked)
	hook := func(name, event string) Hook {
		return Hook{Name: name, Kind: "ConfigMap", Events: []string{event},
			Manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n  namespace: jobs\n"}
	}
	hooks := []Hook{hook("migrate", "pre-upgrade"), hook("smoke", "test")}
	if got := UpgradeHooks(hooks); len(got) != 1 || got[0].Name != "migrate" {
		t.Fatalf("upgrade hooks %+v", got)
	}
	current := upgradeCurrent(t, r)
	denied, _ := r.ReviewManifest(t.Context(), "apps", current, planManifest, hooks)
	if len(denied) != 1 || denied[0].Verb != "delete" || denied[0].Resource != "configmaps" || denied[0].Namespace != "jobs" {
		t.Fatalf("denied %+v", denied)
	}
	withoutHooks := asked
	asked = 0
	r.ReviewManifest(t.Context(), "apps", current, planManifest, nil)
	// The pre-upgrade hook adds create, delete, get, list and watch in its
	// namespace; the test hook nothing.
	if withoutHooks-asked != 5 {
		t.Fatalf("reviews with hooks %d, without %d", withoutHooks, asked)
	}
}

func TestPlan_UnservedKindIsUnknown(t *testing.T) {
	manifest := "apiVersion: example.com/v1\nkind: Widget\nmetadata:\n  name: w\n"
	fixtures := []fixture{{namespace: "apps", name: "web", status: "deployed", revision: 1, record: recordFor(t, "web", "1.0.0", "deployed", manifest, 1)}}
	r, _ := newTestReader(t, fixtures)
	asked := 0
	reviewsAnswer(t, r, func(*authorizationv1.ResourceAttributes) bool { return false }, &asked)
	resp, err := r.Plan(t.Context(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.PermissionsUnknown {
		t.Fatal("an unserved kind must make the answer unknown")
	}
}

func TestPlan_RejectsBadRequests(t *testing.T) {
	r, _ := newTestReader(t, planFixtures(t))
	if _, err := r.Plan(t.Context(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, 0); err == nil {
		t.Fatal("rollback without a revision")
	}
	if _, err := r.Plan(t.Context(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_UNSPECIFIED, 1); err == nil {
		t.Fatal("unknown operation")
	}
	if _, err := r.Plan(t.Context(), "apps", "web", scoutv1.HelmOperationKind_HELM_OPERATION_KIND_ROLLBACK, 9); err == nil {
		t.Fatal("missing revision")
	}
}

// Package service - helm_mapapis_test.go: the pure parts of the unserved API
// checks: which hooks a check reads, how a refusal is worded, why a release's
// records cannot be mapped.
package service

import (
	"errors"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/core/helm"
)

// servedExcept serves every API but the listed group/versions; fail makes
// every check fail.
type servedExcept struct {
	gone map[string]bool
	fail error
}

func (s servedExcept) Serves(gvk schema.GroupVersionKind) (bool, error) {
	if s.fail != nil {
		return false, s.fail
	}
	return !s.gone[gvk.GroupVersion().String()], nil
}

func (s servedExcept) VersionsOf(string, string) ([]string, error) { return nil, s.fail }

const (
	gonePDB   = "apiVersion: policy/v1beta1\nkind: PodDisruptionBudget\nmetadata:\n  name: pdb\n"
	goneHPA   = "apiVersion: autoscaling/v2beta2\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: hpa\n"
	servedCM  = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n"
	goneBatch = "apiVersion: batch/v1beta1\nkind: CronJob\nmetadata:\n  name: job\n"
)

func releaseWithHooks() *helm.Release {
	return &helm.Release{
		Manifest: servedCM + "---\n" + gonePDB,
		Hooks: []helm.Hook{
			{Name: "rb", Manifest: goneHPA, Events: []string{"pre-rollback"}},
			{Name: "del", Manifest: goneBatch, Events: []string{"post-delete"}},
			{Name: "same", Manifest: gonePDB, Events: []string{"pre-rollback"}},
		},
	}
}

func gone() servedExcept {
	return servedExcept{gone: map[string]bool{"policy/v1beta1": true, "autoscaling/v2beta2": true, "batch/v1beta1": true}}
}

func TestUnservedOf_HooksByEvent(t *testing.T) {
	rel := releaseWithHooks()
	cases := []struct {
		name   string
		events []string
		want   []string
	}{
		{"manifest only", noHooks, []string{"policy/v1beta1 PodDisruptionBudget"}},
		{"rollback hooks", rollbackHooks, []string{"policy/v1beta1 PodDisruptionBudget", "autoscaling/v2beta2 HorizontalPodAutoscaler"}},
		{"delete hooks", uninstallHooks, []string{"policy/v1beta1 PodDisruptionBudget", "batch/v1beta1 CronJob"}},
		{"all hooks", nil, []string{"policy/v1beta1 PodDisruptionBudget", "autoscaling/v2beta2 HorizontalPodAutoscaler", "batch/v1beta1 CronJob"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := unservedOf(rel, tc.events, gone())
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUnservedOf_DiscoveryFailureIsAnError(t *testing.T) {
	if _, err := unservedOf(releaseWithHooks(), nil, servedExcept{fail: errors.New("boom")}); err == nil {
		t.Fatal("a failed discovery must not read as served")
	}
}

func TestHookManifests_NilTakesAll(t *testing.T) {
	if got := hookManifests(releaseWithHooks(), nil); len(got) != 3 {
		t.Fatalf("nil events: got %d hooks, want 3", len(got))
	}
	got := hookManifests(releaseWithHooks(), uninstallHooks)
	if len(got) != 1 || got[0].Name != "del" {
		t.Fatalf("delete hooks: got %+v", got)
	}
}

func TestRefusal(t *testing.T) {
	text := func(list string) string { return "uses " + list }
	if got := refusal(nil, nil, text); got != "" {
		t.Fatalf("no APIs: got %q", got)
	}
	if got := refusal(nil, []string{"a", "b"}, text); got != "uses a, b" {
		t.Fatalf("got %q", got)
	}
	if got := refusal(errors.New("boom"), []string{"a"}, text); !strings.HasPrefix(got, "Could not check") {
		t.Fatalf("a failed check must refuse, got %q", got)
	}
}

func rel(version int, status, manifest string, hooks ...helm.Hook) *helm.Release {
	return &helm.Release{Version: version, Info: helm.Info{Status: status}, Manifest: manifest, Hooks: hooks}
}

func baseOf(b helm.UpgradeBase) func() (helm.UpgradeBase, error) {
	return func() (helm.UpgradeBase, error) { return b, nil }
}

func TestRefusalFor(t *testing.T) {
	dirty := rel(3, "deployed", servedCM+"---\n"+gonePDB)
	clean := rel(2, "superseded", servedCM)
	mapBase := baseOf(helm.UpgradeBase{Revision: 3, Status: "deployed", Release: dirty, LastRevision: 3, LastStatus: "deployed"})
	keptGone := "apiVersion: policy/v1beta1\nkind: PodDisruptionBudget\nmetadata:\n  name: pdb\n  annotations:\n    helm.sh/resource-policy: ' Keep '\n"
	cases := []struct {
		name      string
		uninstall bool
		latest    *helm.Release
		target    *helm.Release
		served    servedExcept
		base      func() (helm.UpgradeBase, error)
		want      string
	}{
		{"uninstall, unserved", true, dirty, nil, gone(), mapBase,
			"This release uses APIs the cluster no longer serves (policy/v1beta1 PodDisruptionBudget): map them first, or the uninstall would stop half way."},
		{"uninstall, only a kept object unserved", true, rel(3, "deployed", servedCM+"---\n"+keptGone), nil, gone(), mapBase, ""},
		{"uninstall, a delete hook unserved", true,
			rel(3, "deployed", servedCM, helm.Hook{Name: "del", Manifest: goneBatch, Events: []string{"pre-delete"}}), nil, gone(), mapBase, "batch/v1beta1 CronJob"},
		{"uninstall of an uninstalled release purges", true, rel(3, "uninstalled", gonePDB), nil, gone(), mapBase, ""},
		{"redeploy, map", false, dirty, dirty, gone(), mapBase, "This revision uses APIs the cluster no longer serves (policy/v1beta1 PodDisruptionBudget): map them first, or the redeploy would fail."},
		{"redeploy of a failed upgrade over a clean base", false, rel(3, "failed", gonePDB), nil, gone(),
			baseOf(helm.UpgradeBase{Revision: 2, Status: "deployed", Release: clean, LastRevision: 3, LastStatus: "failed"}),
			"upgrade the release to replace its latest revision, or the redeploy would fail."},
		{"rollback to an unserved revision", false, rel(3, "deployed", servedCM), rel(2, "superseded", gonePDB), gone(), mapBase,
			"Revision 2 uses APIs the cluster no longer serves (policy/v1beta1 PodDisruptionBudget): the rollback would fail and leave the release pending."},
		{"rollback with a target rollback hook unserved", false, rel(3, "deployed", servedCM),
			rel(2, "superseded", servedCM, helm.Hook{Name: "rb", Manifest: goneHPA, Events: []string{"post-rollback"}}), gone(), mapBase, "autoscaling/v2beta2"},
		{"rollback from an unserved latest", false, dirty, clean, gone(), mapBase,
			"The latest revision uses APIs the cluster no longer serves (policy/v1beta1 PodDisruptionBudget): map them first, or the rollback would fail."},
		{"a pending latest is mapped", false, rel(3, "pending-upgrade", gonePDB), clean, gone(),
			baseOf(helm.UpgradeBase{Revision: 3, Status: "pending-upgrade", Release: rel(3, "pending-upgrade", gonePDB), LastRevision: 3, LastStatus: "pending-upgrade"}),
			"The latest revision uses APIs the cluster no longer serves (policy/v1beta1 PodDisruptionBudget): map them first, or the rollback would fail."},
		{"no fix for an uninstalled release", false, rel(3, "uninstalled", gonePDB), clean, gone(),
			baseOf(helm.UpgradeBase{LastRevision: 3, LastStatus: "uninstalled"}),
			"The latest revision uses APIs the cluster no longer serves (policy/v1beta1 PodDisruptionBudget): the rollback would fail."},
		{"a clean rollback", false, rel(3, "deployed", servedCM), clean, gone(), mapBase, ""},
		{"a failed discovery refuses", false, dirty, dirty, servedExcept{fail: errors.New("boom")}, mapBase, "Could not check the APIs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.target
			if target == nil {
				target = tc.latest
			}
			got := refusalFor(tc.uninstall, tc.latest, target, tc.served, tc.base)
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWithoutKept(t *testing.T) {
	manifest := "# Source: a.yaml\n" + servedCM + "---\n" + "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\n  annotations:\n    helm.sh/resource-policy: keep\n"
	got := helm.WithoutKept(manifest)
	if strings.Contains(got, "Secret") || !strings.Contains(got, "ConfigMap") {
		t.Fatalf("got %q", got)
	}
}

func TestMapBaseRefusal(t *testing.T) {
	ok := helm.UpgradeBase{Revision: 2, Status: "deployed", Release: &helm.Release{}, LastRevision: 3, LastStatus: "failed"}
	cases := []struct {
		name string
		base helm.UpgradeBase
		want string
	}{
		{"mappable", ok, ""},
		{"pending is mapped", helm.UpgradeBase{Revision: 3, Release: &helm.Release{}, LastRevision: 3, LastStatus: "pending-upgrade"}, ""},
		{"uninstalled", helm.UpgradeBase{LastRevision: 3, LastStatus: "uninstalled"}, "uninstalled"},
		{"no base", helm.UpgradeBase{LastRevision: 1, LastStatus: "unknown"}, "no revision to map"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapBaseRefusal(tc.base)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want it to say %q", got, tc.want)
			}
		})
	}
}

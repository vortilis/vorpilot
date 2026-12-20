// mapapis_test.go: MapAPIs in the SDK's store, the in-memory driver and the
// Secret driver over a fake cluster. A new deployed revision with the mapped
// manifest and hooks (a hook left empty dropped) and the plugin's
// description, the older deployed one superseded and otherwise untouched (a
// deep copy); the base chosen as helm upgrade does (a failed latest skipped
// for the deployed one before it; a failed install kept failed; a pending
// latest mapped and deployed, as the plugin does); refusals when
// uninstalled, changed since the plan (revision, digest, a revision created
// meanwhile) or with nothing to map; the history limit set.
package ops

import (
	"errors"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/action"
	helmrelease "helm.sh/helm/v4/pkg/release"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"vortilis.com/vorpilot/internal/core/helm/mapapis"
)

// servedHPA serves autoscaling/v2 HorizontalPodAutoscalers, and nothing of policy/v1beta1.
type servedHPA struct{}

func (servedHPA) Serves(gvk schema.GroupVersionKind) (bool, error) {
	return gvk.Group == "autoscaling" && gvk.Version == "v2" || gvk.Group == "" && gvk.Version == "v1", nil
}

func (servedHPA) VersionsOf(group, _ string) ([]string, error) {
	if group == "autoscaling" {
		return []string{"v2"}, nil
	}
	return nil, nil
}

const (
	oldHPA = "---\n# Source: web/templates/hpa.yaml\napiVersion: autoscaling/v2beta2\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: web\n"
	newHPA = "---\n# Source: web/templates/hpa.yaml\napiVersion: autoscaling/v2\nkind: HorizontalPodAutoscaler\nmetadata:\n  name: web\n"
	oldPSP = "apiVersion: policy/v1beta1\nkind: PodSecurityPolicy\nmetadata:\n  name: psp\n"
)

// mappable is revision n of web with an unserved HPA, a hook holding only a
// PodSecurityPolicy and one holding an HPA.
func mappable(n int, status rcommon.Status) *release.Release {
	rel := revision(n, status)
	rel.Manifest = oldHPA
	rel.Info.Description = "Upgrade complete"
	rel.Hooks = []*release.Hook{
		{Name: "psp", Kind: "PodSecurityPolicy", Manifest: oldPSP, Events: []release.HookEvent{release.HookPreDelete}},
		{Name: "hpa", Kind: "HorizontalPodAutoscaler", Manifest: oldHPA, Events: []release.HookEvent{release.HookPostUpgrade}},
	}
	return rel
}

// mapRequest is MapAPIs of web as its plan would show it.
func mapRequest(t *testing.T, cfg *action.Configuration) Request {
	t.Helper()
	latest, base, err := MapBase(cfg, "web")
	if err != nil {
		t.Fatal(err)
	}
	_, _, mappings, err := MapRevision(base, servedHPA{})
	if err != nil {
		t.Fatal(err)
	}
	return Request{Kind: MapAPIs, Namespace: "apps", Release: "web", ExpectedRevision: latest.Version,
		MappingDigest: mapapis.Digest(mappings), served: servedHPA{}}
}

func get(t *testing.T, cfg *action.Configuration, version int) *release.Release {
	t.Helper()
	r, err := cfg.Releases.Get("web", version)
	if err != nil {
		t.Fatal(err)
	}
	return r.(*release.Release)
}

func TestMapAPIs_NewRevision(t *testing.T) {
	for name, store := range map[string]func() driver.Driver{
		"memory":  func() driver.Driver { return driver.NewMemory() },
		"secrets": func() driver.Driver { return driver.NewSecrets(k8sfake.NewClientset().CoreV1().Secrets("apps")) },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := fixture(t)
			cfg.Releases = storage.Init(store())
			for _, rel := range []*release.Release{revision(1, rcommon.StatusSuperseded), mappable(2, rcommon.StatusDeployed)} {
				if err := cfg.Releases.Create(rel); err != nil {
					t.Fatal(err)
				}
			}
			res, err := runWith(cfg, mapRequest(t, cfg))
			if err != nil {
				t.Fatal(err)
			}
			if res.Mapped != 3 || cfg.Releases.MaxHistory != MaxHistory {
				t.Fatalf("mapped %d, history limit %d", res.Mapped, cfg.Releases.MaxHistory)
			}
			if h := history(t, cfg); h[3] != rcommon.StatusDeployed || h[2] != rcommon.StatusSuperseded {
				t.Fatalf("history %v", h)
			}
			mapped, old := get(t, cfg, 3), get(t, cfg, 2)
			if mapped.Manifest != newHPA || mapped.Info.Description != MapAPIsDescription {
				t.Fatalf("revision 3: %q / %q", mapped.Manifest, mapped.Info.Description)
			}
			if len(mapped.Hooks) != 1 || mapped.Hooks[0].Name != "hpa" || mapped.Hooks[0].Manifest != newHPA {
				t.Fatalf("hooks %+v: the PSP hook goes, the HPA one is mapped", mapped.Hooks)
			}
			if old.Manifest != oldHPA || old.Info.Description != "Upgrade complete" || len(old.Hooks) != 2 || old.Hooks[1].Manifest != oldHPA {
				t.Fatalf("revision 2 changed beyond its status: %q %q %d", old.Manifest, old.Info.Description, len(old.Hooks))
			}
		})
	}
}

func TestMapAPIs_Base(t *testing.T) {
	cfg := fixture(t, mappable(1, rcommon.StatusDeployed), revision(2, rcommon.StatusFailed))
	if _, err := runWith(cfg, mapRequest(t, cfg)); err != nil {
		t.Fatal(err)
	}
	if h := history(t, cfg); h[3] != rcommon.StatusDeployed || h[1] != rcommon.StatusSuperseded || h[2] != rcommon.StatusFailed {
		t.Fatalf("history %v: the deployed revision before a failed one is mapped", h)
	}

	failed := fixture(t, mappable(1, rcommon.StatusFailed))
	if _, err := runWith(failed, mapRequest(t, failed)); err != nil {
		t.Fatal(err)
	}
	if h := history(t, failed); h[2] != rcommon.StatusFailed || h[1] != rcommon.StatusFailed {
		t.Fatalf("history %v: a failed install stays failed, mapped", h)
	}

	// A stuck upgrade: the pending revision is mapped, its copy deployed, the
	// pending one and the deployed one before it superseded.
	stuck := fixture(t, revision(1, rcommon.StatusDeployed), mappable(2, rcommon.StatusPendingUpgrade))
	if _, err := runWith(stuck, mapRequest(t, stuck)); err != nil {
		t.Fatal(err)
	}
	h := history(t, stuck)
	if h[3] != rcommon.StatusDeployed || h[2] != rcommon.StatusSuperseded || h[1] != rcommon.StatusSuperseded {
		t.Fatalf("history %v: a pending latest is mapped as the plugin does", h)
	}
	if get(t, stuck, 3).Manifest != newHPA {
		t.Fatal("the pending revision's manifest is the one mapped")
	}
}

// existsDriver refuses every new record, as if another client stored it first.
type existsDriver struct{ *driver.Memory }

func (existsDriver) Create(string, helmrelease.Releaser) error { return driver.ErrReleaseExists }

func TestMapAPIs_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		revisions []*release.Release
		edit      func(*Request)
		want      error
	}{
		"uninstalled": {[]*release.Release{mappable(1, rcommon.StatusUninstalled)}, nil, ErrMapUninstalled},
		"revision":    {[]*release.Release{mappable(1, rcommon.StatusDeployed)}, func(r *Request) { r.ExpectedRevision = 9 }, ErrMapChanged},
		"digest":      {[]*release.Release{mappable(1, rcommon.StatusDeployed)}, func(r *Request) { r.MappingDigest = "sha256:x" }, ErrMapChanged},
		"nothing":     {[]*release.Release{revision(1, rcommon.StatusDeployed)}, nil, ErrMapNothing},
	} {
		cfg := fixture(t, tc.revisions...)
		req := Request{Kind: MapAPIs, Namespace: "apps", Release: "web", ExpectedRevision: 1, MappingDigest: "sha256:none", served: servedHPA{}}
		if latest, base, err := MapBase(cfg, "web"); err == nil {
			_, _, mappings, _ := MapRevision(base, servedHPA{})
			req.ExpectedRevision, req.MappingDigest = latest.Version, mapapis.Digest(mappings)
		}
		if tc.edit != nil {
			tc.edit(&req)
		}
		if _, err := runWith(cfg, req); !errors.Is(err, tc.want) {
			t.Errorf("%s: err %v, want %v", name, err, tc.want)
		}
	}

	memory := driver.NewMemory()
	cfg := fixture(t)
	cfg.Releases = storage.Init(memory)
	if err := cfg.Releases.Create(mappable(1, rcommon.StatusDeployed)); err != nil {
		t.Fatal(err)
	}
	req := mapRequest(t, cfg)
	cfg.Releases = storage.Init(existsDriver{memory})
	if _, err := mapAPIs(cfg, req, servedHPA{}, time.Now()); !errors.Is(err, ErrMapChanged) {
		t.Fatalf("a revision stored meanwhile: %v", err)
	}
	if h := history(t, cfg); h[1] != rcommon.StatusDeployed || len(h) != 1 {
		t.Fatalf("history %v: nothing superseded when the new record failed", h)
	}
}

func TestMapAPIs_Validate(t *testing.T) {
	if err := (Request{Kind: MapAPIs, Namespace: "apps", Release: "web"}).Validate(); err == nil {
		t.Fatal("a map without its plan's revision and digest")
	}
}

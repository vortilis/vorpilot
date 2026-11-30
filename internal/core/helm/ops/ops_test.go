// ops_test.go runs the operations through the Helm SDK against an in-memory
// release store and a fake cluster: which revision a rollback or a redeploy
// produces, what an uninstall keeps, and that keep-history leaves the release
// behind for a later rollback.
package ops

import (
	"io"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
)

const keptManifest = `apiVersion: v1
kind: ConfigMap
metadata:
  name: keep-me
  annotations:
    helm.sh/resource-policy: keep
---
apiVersion: v1
kind: Secret
metadata:
  name: fixture
`

func fixture(t *testing.T, revisions ...*release.Release) *action.Configuration {
	t.Helper()
	cfg := &action.Configuration{
		Releases:     storage.Init(driver.NewMemory()),
		KubeClient:   &kubefake.PrintingKubeClient{Out: io.Discard},
		Capabilities: common.DefaultCapabilities,
	}
	for _, rel := range revisions {
		if err := cfg.Releases.Create(rel); err != nil {
			t.Fatal(err)
		}
	}
	return cfg
}

func revision(n int, status rcommon.Status) *release.Release {
	rel := release.Mock(&release.MockReleaseOptions{Name: "web", Namespace: "apps", Version: n, Status: status})
	rel.Hooks = nil
	return rel
}

func history(t *testing.T, cfg *action.Configuration) map[int]rcommon.Status {
	t.Helper()
	all, err := cfg.Releases.History("web")
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]rcommon.Status{}
	for _, r := range all {
		rel := r.(*release.Release)
		out[rel.Version] = rel.Info.Status
	}
	return out
}

func TestRollbackAddsARevisionFromTheTarget(t *testing.T) {
	cfg := fixture(t, revision(1, rcommon.StatusSuperseded), revision(2, rcommon.StatusDeployed))
	if _, err := runWith(cfg, Request{Kind: Rollback, Namespace: "apps", Release: "web", Revision: 1}); err != nil {
		t.Fatal(err)
	}
	h := history(t, cfg)
	if h[3] != rcommon.StatusDeployed || h[2] != rcommon.StatusSuperseded {
		t.Fatalf("history %v", h)
	}
}

func TestRedeployIsARollbackToTheCurrentRevision(t *testing.T) {
	cfg := fixture(t, revision(1, rcommon.StatusSuperseded), revision(2, rcommon.StatusDeployed))
	if _, err := runWith(cfg, Request{Kind: Rollback, Namespace: "apps", Release: "web", Revision: 2}); err != nil {
		t.Fatal(err)
	}
	last, err := cfg.Releases.Last("web")
	if err != nil {
		t.Fatal(err)
	}
	if rel := last.(*release.Release); rel.Version != 3 || rel.Manifest != release.MockManifest {
		t.Fatalf("got revision %d", rel.Version)
	}
}

func TestRollbackFromAPendingRelease(t *testing.T) {
	cfg := fixture(t, revision(1, rcommon.StatusDeployed), revision(2, rcommon.StatusPendingUpgrade))
	if _, err := runWith(cfg, Request{Kind: Rollback, Namespace: "apps", Release: "web", Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if h := history(t, cfg); h[3] != rcommon.StatusDeployed {
		t.Fatalf("history %v", h)
	}
}

func TestRollbackToAMissingRevisionFails(t *testing.T) {
	cfg := fixture(t, revision(1, rcommon.StatusDeployed))
	if _, err := runWith(cfg, Request{Kind: Rollback, Namespace: "apps", Release: "web", Revision: 7}); err == nil {
		t.Fatal("rollback to a missing revision succeeded")
	}
}

func TestUninstallReportsKeptResources(t *testing.T) {
	rel := revision(1, rcommon.StatusDeployed)
	rel.Manifest = keptManifest
	cfg := fixture(t, rel)
	res, err := runWith(cfg, Request{Kind: Uninstall, Namespace: "apps", Release: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Kept) != 1 || res.Kept[0] != "ConfigMap/keep-me" {
		t.Fatalf("kept %v", res.Kept)
	}
	if _, err := cfg.Releases.History("web"); err == nil {
		if h := history(t, cfg); len(h) != 0 {
			t.Fatalf("records left: %v", h)
		}
	}
}

func TestUninstallKeepHistoryThenRollback(t *testing.T) {
	cfg := fixture(t, revision(1, rcommon.StatusDeployed))
	if _, err := runWith(cfg, Request{Kind: Uninstall, Namespace: "apps", Release: "web", KeepHistory: true}); err != nil {
		t.Fatal(err)
	}
	if h := history(t, cfg); h[1] != rcommon.StatusUninstalled {
		t.Fatalf("history %v", h)
	}
	if _, err := runWith(cfg, Request{Kind: Rollback, Namespace: "apps", Release: "web", Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if h := history(t, cfg); h[2] != rcommon.StatusDeployed {
		t.Fatalf("history %v", h)
	}
}

func TestValidate(t *testing.T) {
	for name, req := range map[string]Request{
		"no release":         {Kind: Rollback, Namespace: "apps", Revision: 1},
		"rollback no target": {Kind: Rollback, Namespace: "apps", Release: "web"},
		"unknown kind":       {Namespace: "apps", Release: "web"},
	} {
		if req.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if (Request{Kind: Uninstall, Namespace: "apps", Release: "web"}).Validate() != nil {
		t.Error("uninstall rejected")
	}
}

func TestParseKept(t *testing.T) {
	got := parseKept("These resources were kept due to the resource policy:\n[ConfigMap] a\n[Secret] b\n")
	if len(got) != 2 || got[0] != "ConfigMap/a" || got[1] != "Secret/b" {
		t.Fatalf("%v", got)
	}
	if parseKept("") != nil {
		t.Fatal("empty note")
	}
}

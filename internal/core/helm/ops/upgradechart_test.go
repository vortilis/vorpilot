// upgradechart_test.go runs chart upgrades through the Helm SDK against an
// in-memory store and a fake cluster: the new chart renders whole with its
// vendored subchart and the user's values, and a chart missing a dependency
// it names is refused before anything is stored.
package ops

import (
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	release "helm.sh/helm/v4/pkg/release/v1"
)

const subchartTemplate = `apiVersion: v1
kind: ConfigMap
metadata:
  name: one
data:
  greeting: {{ .Values.greeting | default "hi" | quote }}
`

// newParentChart is parent 0.2.0; withSubchart vendors "one" in it.
func newParentChart(withSubchart bool) *chart.Chart {
	now := time.Unix(1764000000, 0).UTC()
	parent := &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: "v2", Name: "parent", Version: "0.2.0",
			Dependencies: []*chart.Dependency{{Name: "one", Version: "0.3.0"}}},
		Templates: []*common.File{{Name: "templates/cm.yaml", ModTime: now, Data: []byte(parentTemplate)}},
		Values:    map[string]any{},
	}
	if withSubchart {
		parent.AddDependency(&chart.Chart{
			Metadata:  &chart.Metadata{APIVersion: "v2", Name: "one", Version: "0.3.0"},
			Templates: []*common.File{{Name: "templates/cm.yaml", ModTime: now, Data: []byte(subchartTemplate)}},
			Values:    map[string]any{"replicas": 1},
		})
	}
	return parent
}

func TestUpgradeChartRendersTheNewChartWhole(t *testing.T) {
	cfg := fixture(t, parentRelease())
	values := map[string]any{"message": "new", "one": map[string]any{"greeting": "hey"}}
	res, err := runWith(cfg, Request{Kind: UpgradeChart, Namespace: "apps", Release: "demo", Chart: newParentChart(true), Values: values})
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(res.Manifest); len(got) != 2 || got[0] != "parent/charts/one/templates/cm.yaml" || got[1] != "parent/templates/cm.yaml" {
		t.Fatalf("sources %v", got)
	}
	if !strings.Contains(res.Manifest, `greeting: "hey"`) || !strings.Contains(res.Manifest, `message: "new"`) {
		t.Fatalf("values not rendered:\n%s", res.Manifest)
	}
	// The values Helm stores carry the subchart's defaults, not the user's.
	if one, _ := res.ChartValues["one"].(map[string]any); one["replicas"] != 1 || one["greeting"] != nil {
		t.Fatalf("stored chart values %v", res.ChartValues)
	}
	last, _ := cfg.Releases.Last("demo")
	rel := last.(*release.Release)
	if rel.Version != 2 || rel.Chart.Metadata.Version != "0.2.0" {
		t.Fatalf("stored revision %d chart %s", rel.Version, rel.Chart.Metadata.Version)
	}
	// The old revision's subchart hook is gone: the new chart has none.
	if len(rel.Hooks) != 0 {
		t.Fatalf("hooks %+v", rel.Hooks)
	}
}

func TestUpgradeChartRunsTheNewChartsHooks(t *testing.T) {
	cfg := fixture(t, parentRelease())
	target := newParentChart(true)
	target.Templates = append(target.Templates, &common.File{Name: "templates/migrate.yaml", Data: []byte(
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: migrate\n  annotations:\n    helm.sh/hook: pre-upgrade\n")})
	res, err := runWith(cfg, Request{Kind: UpgradeChart, Namespace: "apps", Release: "demo", Chart: target})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hooks) != 1 || res.Hooks[0].Name != "migrate" || res.Hooks[0].Events[0] != "pre-upgrade" {
		t.Fatalf("result hooks %+v", res.Hooks)
	}
	last, _ := cfg.Releases.Last("demo")
	rel := last.(*release.Release)
	if len(rel.Hooks) != 1 || rel.Hooks[0].Name != "migrate" || rel.Hooks[0].LastRun.Phase != release.HookPhaseSucceeded {
		t.Fatalf("hooks %+v", rel.Hooks)
	}
}

func TestDryRunValuesUpgradeReportsTheHooks(t *testing.T) {
	prev := parentRelease()
	prev.Chart.Templates = append(prev.Chart.Templates, &common.File{Name: "templates/hook.yaml", Data: []byte(
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: hook\n  annotations:\n    helm.sh/hook: pre-upgrade\n")})
	cfg := fixture(t, prev)
	res, err := runWith(cfg, Request{Kind: UpgradeValues, Namespace: "apps", Release: "demo", Values: map[string]any{"message": "x"}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, hook := range res.Hooks {
		names = append(names, hook.Name)
	}
	if len(res.Hooks) != 2 {
		t.Fatalf("hooks %v", names)
	}
}

func TestUpgradeChartRefusesAMissingDependency(t *testing.T) {
	cfg := fixture(t, parentRelease())
	_, err := runWith(cfg, Request{Kind: UpgradeChart, Namespace: "apps", Release: "demo", Chart: newParentChart(false)})
	if err == nil || !strings.Contains(err.Error(), "missing in charts/") {
		t.Fatalf("err %v", err)
	}
	if last, _ := cfg.Releases.Last("demo"); last.(*release.Release).Version != 1 {
		t.Fatal("a refused upgrade stored a revision")
	}
}

func TestChartUpgradeNeedsTheChart(t *testing.T) {
	if (Request{Kind: UpgradeChart, Namespace: "a", Release: "b", DryRun: true}).Validate() != nil {
		t.Fatal("dry-run chart upgrade refused")
	}
	cfg := fixture(t, parentRelease())
	if _, err := runWith(cfg, Request{Kind: UpgradeChart, Namespace: "apps", Release: "demo"}); err == nil {
		t.Fatal("chart upgrade without a chart ran")
	}
}

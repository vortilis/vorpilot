// fullrender_test.go runs a full render through the Helm SDK against an
// in-memory store and a fake cluster: a fetched subchart renders under the
// alias Helm had renamed its dependency to, takes its values, and its
// condition turns it off; a fetch that does not match the dependencies is
// refused.
package ops

import (
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	release "helm.sh/helm/v4/pkg/release/v1"
)

// fetchedSub is the chart parentRelease's dependency "one" aliases.
func fetchedSub() *chart.Chart {
	return &chart.Chart{
		Metadata:  &chart.Metadata{APIVersion: "v2", Name: "sub", Version: "0.2.0"},
		Templates: []*common.File{{Name: "templates/cm.yaml", ModTime: time.Unix(1764000000, 0), Data: []byte(subchartTemplate)}},
		Values:    map[string]any{},
	}
}

func TestFullRenderRendersTheAliasedSubchart(t *testing.T) {
	cfg := fixture(t, parentRelease())
	values := map[string]any{"message": "new", "one": map[string]any{"greeting": "hey"}}
	res, err := runWith(cfg, Request{Kind: UpgradeValues, Namespace: "apps", Release: "demo", Values: values, Subcharts: []*chart.Chart{fetchedSub()}})
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(res.Manifest); len(got) != 2 || got[0] != "parent/charts/one/templates/cm.yaml" {
		t.Fatalf("sources %v", got)
	}
	if !strings.Contains(res.Manifest, `greeting: "hey"`) || strings.Contains(res.Manifest, postRenderFilenameAnnotation) {
		t.Fatalf("manifest:\n%s", res.Manifest)
	}
	last, _ := cfg.Releases.Last("demo")
	if rel := last.(*release.Release); len(rel.Hooks) != 0 {
		t.Fatalf("the old subchart hook was carried over: %+v", rel.Hooks)
	}

	// Its condition off: the subchart's objects leave the manifest.
	res, err = runWith(cfg, Request{Kind: UpgradeValues, Namespace: "apps", Release: "demo",
		Values: map[string]any{"one": map[string]any{"enabled": false}}, Subcharts: []*chart.Chart{fetchedSub()}})
	if err != nil {
		t.Fatal(err)
	}
	if got := sources(res.Manifest); len(got) != 1 || got[0] != "parent/templates/cm.yaml" {
		t.Fatalf("disabled sources %v", got)
	}
}

func TestFullRenderRefusesAMismatchedFetch(t *testing.T) {
	cfg := fixture(t, parentRelease())
	if _, err := runWith(cfg, Request{Kind: UpgradeValues, Namespace: "apps", Release: "demo", Subcharts: []*chart.Chart{}}); err == nil {
		t.Fatal("no subcharts for one dependency accepted")
	}
	if (Request{Kind: Rollback, Namespace: "a", Release: "b", Revision: 1, Subcharts: []*chart.Chart{}}).Validate() == nil {
		t.Fatal("subcharts on a rollback accepted")
	}
}

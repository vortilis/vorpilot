// full_render_test.go pins the full render plan: the enabled subcharts with
// their own names and locked versions (an aliased one asking for a range
// included), the installed version from the helm.sh/chart label, the disabled
// ones apart, and the refusal of a subchart Helm cannot fetch.
package helm

import (
	"reflect"
	"strings"
	"testing"
)

const fullRenderManifest = `---
# Source: app/charts/cache/templates/deploy.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: cache
  labels:
    helm.sh/chart: cache-18.1.0
---
# Source: app/charts/db/templates/sts.yaml
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: db
`

func fullRenderChart() Chart {
	return Chart{
		Metadata: ChartMetadata{Name: "app", Dependencies: []Dependency{
			// Aliased "redis" as "cache": Helm renamed it, the range stays.
			{Name: "cache", Alias: "cache", Version: "^18.0.0", Repository: "oci://registry-1.docker.io/bitnamicharts", Enabled: true},
			{Name: "db", Version: "12.x", Repository: "https://charts.example.com", Enabled: true},
		}},
		Lock: &ChartLock{Dependencies: []Dependency{
			{Name: "redis", Version: "18.1.0", Repository: "oci://registry-1.docker.io/bitnamicharts"},
			{Name: "metrics", Version: "1.0.0", Repository: "https://charts.example.com"},
		}},
	}
}

func TestFullRenderPlan(t *testing.T) {
	fetches, disabled, reason := FullRenderPlan(fullRenderChart(), fullRenderManifest)
	if reason != "" {
		t.Fatal(reason)
	}
	want := []SubchartFetch{
		{Index: 0, Name: "redis", ValuesKey: "cache", Repository: "oci://registry-1.docker.io/bitnamicharts", Version: "18.1.0", Locked: true, Installed: "18.1.0"},
		{Index: 1, Name: "db", ValuesKey: "db", Repository: "https://charts.example.com", Version: "12.x"},
	}
	if !reflect.DeepEqual(fetches, want) {
		t.Fatalf("fetches %+v", fetches)
	}
	// The lock's "metrics" belongs to no enabled dependency: disabled.
	if !reflect.DeepEqual(disabled, []string{"metrics"}) {
		t.Fatalf("disabled %v", disabled)
	}
}

func TestFullRenderPlanRefusesLocalSubcharts(t *testing.T) {
	chart := fullRenderChart()
	chart.Metadata.Dependencies[1].Repository = "file://../db"
	if _, _, reason := FullRenderPlan(chart, ""); !strings.Contains(reason, "subchart db comes from file://../db") {
		t.Fatalf("reason %q", reason)
	}
	chart.Metadata.Dependencies[1].Repository = ""
	if _, _, reason := FullRenderPlan(chart, ""); !strings.Contains(reason, "no repository") {
		t.Fatalf("reason %q", reason)
	}
}

func TestLockEntryForAnAliasedRange(t *testing.T) {
	pool := []Dependency{
		{Name: "redis", Version: "18.1.0", Repository: "oci://r"},
		{Name: "redis", Version: "19.0.0", Repository: "oci://r"},
	}
	if i := lockEntryFor(pool, Dependency{Name: "cache", Version: "^18.0.0", Repository: "oci://r"}); i != 0 {
		t.Fatalf("got %d", i)
	}
	// Two versions fit ">=18": ambiguous, no guess.
	if i := lockEntryFor(pool, Dependency{Name: "cache", Version: ">=18.0.0", Repository: "oci://r"}); i != -1 {
		t.Fatalf("ambiguous got %d", i)
	}
	// One chart aliased twice: alike entries, the first serves.
	twice := []Dependency{
		{Name: "redis", Version: "18.1.0", Repository: "oci://r"},
		{Name: "redis", Version: "18.1.0", Repository: "oci://r"},
	}
	if i := lockEntryFor(twice, Dependency{Name: "sessions", Version: "^18.0.0", Repository: "oci://r"}); i != 0 {
		t.Fatalf("aliased twice got %d", i)
	}
}

func TestFullRenderPlanRefusesAnAliasWithoutItsChart(t *testing.T) {
	chart := fullRenderChart()
	chart.Lock = nil // the alias "cache" cannot be traced to its chart
	if _, _, reason := FullRenderPlan(chart, ""); !strings.Contains(reason, "subchart cache is an alias") {
		t.Fatalf("reason %q", reason)
	}
}

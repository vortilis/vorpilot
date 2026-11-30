// subcharts_test.go pins the subchart list against what Helm stored on a
// cluster for a parent with the same chart twice under two aliases, one
// enabled and one disabled: dependencies keep the enabled one under its alias,
// the lock keeps both under the chart's own name.
package helm

import (
	"reflect"
	"testing"
)

func TestSubcharts_EnabledFromDependenciesDisabledFromLock(t *testing.T) {
	chart := Chart{
		Metadata: ChartMetadata{Dependencies: []Dependency{
			{Name: "one", Alias: "one", Version: "0.2.0", Repository: "file://../sub", Condition: "one.enabled", Enabled: true},
		}},
		Lock: &ChartLock{Dependencies: []Dependency{
			{Name: "sub", Version: "0.2.0", Repository: "file://../sub"},
			{Name: "sub", Version: "0.2.0", Repository: "file://../sub"},
		}},
	}
	want := []Subchart{
		{Name: "sub", Alias: "one", Version: "0.2.0", Repository: "file://../sub", Condition: "one.enabled", Enabled: true, ValuesKey: "one"},
		{Name: "sub", Version: "0.2.0", Repository: "file://../sub"},
	}
	if got := Subcharts(chart); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestSubcharts_NoAliasAndNoLock(t *testing.T) {
	chart := Chart{Metadata: ChartMetadata{Dependencies: []Dependency{
		{Name: "redis", Version: "18.0.0", Repository: "oci://r", Enabled: true},
	}}}
	got := Subcharts(chart)
	if len(got) != 1 || got[0].Name != "redis" || got[0].Alias != "" || got[0].ValuesKey != "redis" || !got[0].Enabled {
		t.Fatalf("got %+v", got)
	}
	// Every subchart disabled: only the lock names them.
	disabled := Subcharts(Chart{Lock: &ChartLock{Dependencies: []Dependency{{Name: "vorpilot-rbac-bootstrap", Version: "0.0.0-dev"}}}})
	if len(disabled) != 1 || disabled[0].Enabled || disabled[0].ValuesKey != "" {
		t.Fatalf("disabled: %+v", disabled)
	}
}

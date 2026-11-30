// values_guard_test.go pins the parent-only checks: a subchart's alias, a
// disabled subchart's name and condition paths are guarded; global changes
// are listed leaf by leaf.
package helm

import (
	"reflect"
	"testing"
)

func guardChart() Chart {
	return Chart{
		Metadata: ChartMetadata{Dependencies: []Dependency{
			{Name: "one", Alias: "one", Repository: "file://../sub", Version: "0.2.0", Condition: "one.enabled,global.one.enabled", Tags: []string{"monitoring"}, Enabled: true},
		}},
		Lock: &ChartLock{Dependencies: []Dependency{
			{Name: "sub", Repository: "file://../sub", Version: "0.2.0"},
			{Name: "redis", Repository: "oci://r", Version: "18.0.0"},
		}},
	}
}

func TestSubchartValuesChanges(t *testing.T) {
	previous := map[string]any{"one": map[string]any{"greeting": "hello"}, "message": "a"}
	cases := map[string]struct {
		next map[string]any
		want []string
	}{
		"parent only":         {map[string]any{"one": map[string]any{"greeting": "hello"}, "message": "b"}, nil},
		"subchart by alias":   {map[string]any{"one": map[string]any{"greeting": "hi"}}, []string{"one"}},
		"subchart removed":    {map[string]any{"message": "a"}, []string{"one"}},
		"condition in global": {map[string]any{"one": map[string]any{"greeting": "hello"}, "global": map[string]any{"one": map[string]any{"enabled": false}}}, []string{"global.one.enabled"}},
		"disabled by name":    {map[string]any{"one": map[string]any{"greeting": "hello"}, "redis": map[string]any{"enabled": true}}, []string{"redis"}},
		"tag switched":        {map[string]any{"one": map[string]any{"greeting": "hello"}, "message": "a", "tags": map[string]any{"monitoring": false}}, []string{"tags.monitoring"}},
	}
	for name, tc := range cases {
		if got := SubchartValuesChanges(guardChart(), previous, tc.next); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestGlobalChanges(t *testing.T) {
	previous := map[string]any{"global": map[string]any{"region": "eu", "image": map[string]any{"tag": "1"}}}
	next := map[string]any{"global": map[string]any{"region": "us", "image": map[string]any{"tag": "1"}, "debug": true}}
	if got := GlobalChanges(previous, next); !reflect.DeepEqual(got, []string{"global.debug", "global.region"}) {
		t.Fatalf("got %v", got)
	}
	if got := GlobalChanges(previous, map[string]any{}); !reflect.DeepEqual(got, []string{"global.image.tag", "global.region"}) {
		t.Fatalf("removed: %v", got)
	}
	if got := GlobalChanges(previous, previous); got != nil {
		t.Fatalf("unchanged: %v", got)
	}
}

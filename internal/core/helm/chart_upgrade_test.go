// chart_upgrade_test.go pins which user values count as dropped by a new
// chart version.
package helm

import (
	"reflect"
	"testing"
)

func TestDroppedValuePaths(t *testing.T) {
	oldDefaults := map[string]any{
		"image":          map[string]any{"repository": "web", "tag": ""},
		"replicas":       1,
		"podAnnotations": map[string]any{},
		"legacy":         map[string]any{"enabled": false},
		"sidecar":        "none",
	}
	newDefaults := map[string]any{
		"image":          map[string]any{"repository": "web"},
		"replicaCount":   1,
		"podAnnotations": map[string]any{},
		"sidecar":        "none",
	}
	user := map[string]any{
		"image":          map[string]any{"tag": "1.2", "repository": "mine"},
		"replicas":       3,
		"podAnnotations": map[string]any{"team": "a"},
		"legacy":         map[string]any{"enabled": true},
		"sidecar":        map[string]any{"name": "x"},
		"one":            map[string]any{"enabled": true}, // not declared by the old defaults
	}
	got := DroppedValuePaths(user, oldDefaults, newDefaults)
	want := []string{"image.tag", "legacy.enabled", "replicas"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if DroppedValuePaths(nil, oldDefaults, newDefaults) != nil {
		t.Fatal("no user values, nothing dropped")
	}
}

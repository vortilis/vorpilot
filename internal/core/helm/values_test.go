// values_test.go pins the coalescing of a release's values against what
// `helm get values --all` prints for the same stored release (user over
// defaults, maps merged, a user null removing the key, lists replaced whole).
package helm

import (
	"reflect"
	"testing"
)

func TestCoalesce(t *testing.T) {
	defaults := map[string]any{
		"replicas": 1,
		"image":    map[string]any{"repository": "nginx", "tag": "1.25", "pullPolicy": "IfNotPresent"},
		"ports":    []any{80, 443},
		"probe":    map[string]any{"enabled": true},
		"extra":    nil,
	}
	user := map[string]any{
		"replicas": 3,
		"image":    map[string]any{"tag": "1.27"},
		"ports":    []any{8080},
		"probe":    nil, // the user removes the whole block
		"added":    map[string]any{"x": nil, "y": 1},
	}
	got := Coalesce(defaults, user)
	want := map[string]any{
		"replicas": 3,
		"image":    map[string]any{"repository": "nginx", "tag": "1.27", "pullPolicy": "IfNotPresent"},
		"ports":    []any{8080},
		"added":    map[string]any{"y": 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
	// Inputs untouched.
	if user["probe"] != nil || defaults["image"].(map[string]any)["tag"] != "1.25" {
		t.Fatal("an input changed")
	}
	if _, ok := user["added"].(map[string]any)["x"]; !ok {
		t.Fatal("the user's null was dropped from the input")
	}
}

func TestCoalesce_Empty(t *testing.T) {
	if got := Coalesce(nil, nil); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if got := Coalesce(map[string]any{"a": 1}, nil); got["a"] != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestValuesYAMLAndSubValues(t *testing.T) {
	if out, err := ValuesYAML(nil); err != nil || out != "" {
		t.Fatalf("empty: %q %v", out, err)
	}
	out, err := ValuesYAML(map[string]any{"b": 1, "a": map[string]any{"c": "x"}})
	if err != nil || out != "a:\n  c: x\nb: 1\n" {
		t.Fatalf("yaml: %q %v", out, err)
	}
	values := map[string]any{"cache": map[string]any{"enabled": true}, "flag": true}
	if SubValues(values, "cache")["enabled"] != true || SubValues(values, "flag") != nil || SubValues(nil, "x") != nil {
		t.Fatal("SubValues")
	}
}

// actions_test.go covers the Wails-bridge mappers of ActionService
// (actions.go): the apply mode string → proto enum, where an empty string stays
// SSA and an unknown one is an error rather than a silent SSA, and
// the per-field validation causes passed to the frontend.
package backend

import (
	"testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestMapApplyMode(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want scoutv1.ApplyMode
	}{
		{"", scoutv1.ApplyMode_SERVER_SIDE_APPLY},
		{"SERVER_SIDE_APPLY", scoutv1.ApplyMode_SERVER_SIDE_APPLY},
		{"UPDATE", scoutv1.ApplyMode_UPDATE},
		{"CREATE", scoutv1.ApplyMode_CREATE},
	} {
		got, err := mapApplyMode(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("mapApplyMode(%q) = %v, %v; want %v", tt.in, got, err, tt.want)
		}
	}
	if _, err := mapApplyMode("create"); err == nil {
		t.Error("an unknown mode must be an error, not SSA")
	}
}

func TestMapFieldErrors(t *testing.T) {
	if got := mapFieldErrors(nil); got != nil {
		t.Errorf("no causes → nil, got %v", got)
	}
	got := mapFieldErrors([]*scoutv1.FieldCause{{
		Field: "spec.containers[0].image", Message: "Required value", Type: "FieldValueRequired",
	}})
	if len(got) != 1 || got[0]["field"] != "spec.containers[0].image" ||
		got[0]["message"] != "Required value" || got[0]["type"] != "FieldValueRequired" {
		t.Errorf("unexpected mapping: %v", got)
	}
}

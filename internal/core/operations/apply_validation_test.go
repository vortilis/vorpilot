// apply_validation_test.go pins ApplyManifest's strict field validation: every
// write it makes (server-side apply, UPDATE's PUT, CREATE — in
// apply_create_test.go) asks the server to fail an unknown or misplaced field
// instead of dropping it. With the server's default (Warn) a PUT of
// `capabilities` under the pod's securityContext came back unchanged and the
// editor reported "no changes". The server's own refusal needs a real API
// server (the fake client does not validate); the options are checked here.
package operations

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestApplyPatchOptions_Strict(t *testing.T) {
	for _, tc := range []struct{ dryRun, force bool }{{false, false}, {true, false}, {false, true}} {
		options := buildApplyPatchOptions("scout", tc.dryRun, tc.force)
		if options.FieldValidation != metav1.FieldValidationStrict {
			t.Errorf("dryRun=%v force=%v: field validation %q, want Strict", tc.dryRun, tc.force, options.FieldValidation)
		}
	}
}

func TestUpdateMode_SendsStrict(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		existing := createTestPod("p1", "default", nil)
		existing.SetResourceVersion("7")
		client := newFakeDynamicClient(existing)
		var seen *metav1.UpdateOptions
		client.PrependReactor("update", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
			opts := action.(k8stesting.UpdateActionImpl).UpdateOptions
			seen = &opts
			return false, nil, nil // let the tracker apply it
		})
		manifest := createTestPod("p1", "default", map[string]string{"edited": "yes"})
		manifest.SetResourceVersion("7")

		_, _, err := updateResource(context.Background(), client.Resource(podsGVR).Namespace("default"),
			manifest, "scout", dryRun, scoutv1.ResourceApplyResult_UPDATED)
		if err != nil {
			t.Fatalf("dryRun=%v: %v", dryRun, err)
		}
		if seen == nil {
			t.Fatalf("dryRun=%v: no Update call", dryRun)
		}
		if seen.FieldValidation != metav1.FieldValidationStrict {
			t.Errorf("dryRun=%v: field validation %q, want Strict", dryRun, seen.FieldValidation)
		}
	}
}

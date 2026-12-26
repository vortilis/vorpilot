// Package operations — unit tests for the CREATE apply mode, per-field
// validation causes and the apply-mode guard.
//
// The fake dynamic client ignores CreateOptions.DryRun (its tracker stores the
// object anyway), so dry-run is checked here by the options the Create call
// carries; "nothing was created" is the integration test's job
// (integration tests against a real cluster).
package operations

import (
	"context"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

var podsGVR = schema.GroupVersionResource{Version: "v1", Resource: "pods"}

// TestCreateMode_CreatesWithOptionsAndNoGet: CREATE issues one Create with the
// field manager and dry-run, no GET before it, and reports CREATED / SUCCESS.
func TestCreateMode_CreatesWithOptionsAndNoGet(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		handler := createTestHandler()
		client := newFakeDynamicClient()
		var seen *metav1.CreateOptions
		client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
			opts := action.(k8stesting.CreateActionImpl).CreateOptions
			seen = &opts
			return false, nil, nil // let the tracker store it
		})

		res, err := handler.applyResourceWithResult(context.Background(), "test-cluster", client,
			createTestPod("p1", "default", nil), "scout-form", dryRun, true, scoutv1.ApplyMode_CREATE, false, 0)
		if err != nil {
			t.Fatalf("dryRun=%v: CREATE success must not propagate an error: %v", dryRun, err)
		}
		if res.Status != scoutv1.ApplyManifestResponse_SUCCESS || res.Action != scoutv1.ResourceApplyResult_CREATED {
			t.Errorf("dryRun=%v: got %v / %v, want SUCCESS / CREATED", dryRun, res.Status, res.Action)
		}
		if seen == nil {
			t.Fatalf("dryRun=%v: no Create call", dryRun)
		}
		if seen.FieldManager != "scout-form" {
			t.Errorf("dryRun=%v: field manager %q", dryRun, seen.FieldManager)
		}
		if seen.FieldValidation != metav1.FieldValidationStrict {
			t.Errorf("dryRun=%v: field validation %q, want Strict", dryRun, seen.FieldValidation)
		}
		if wantDry := dryRun; (len(seen.DryRun) == 1 && seen.DryRun[0] == metav1.DryRunAll) != wantDry {
			t.Errorf("dryRun=%v: CreateOptions.DryRun = %v", dryRun, seen.DryRun)
		}
		for _, action := range client.Actions() {
			if action.GetVerb() != "create" {
				t.Errorf("dryRun=%v: unexpected %s before/after Create", dryRun, action.GetVerb())
			}
		}
	}
}

// TestCreateMode_OccupiedNameFailsAndLeavesTheObject: an existing name is a
// FAILED document with reason AlreadyExists (no gRPC error: multi-doc keeps
// going), and the existing object is not touched.
func TestCreateMode_OccupiedNameFailsAndLeavesTheObject(t *testing.T) {
	handler := createTestHandler()
	existing := createTestPod("p1", "default", map[string]string{"owner": "someone-else"})
	client := newFakeDynamicClient(existing)

	res, err := handler.applyResourceWithResult(context.Background(), "test-cluster", client,
		createTestPod("p1", "default", map[string]string{"owner": "form"}), "scout-form", false, false,
		scoutv1.ApplyMode_CREATE, false, 0)
	if err != nil {
		t.Fatalf("an occupied name is a FAILED document, not a request error: %v", err)
	}
	if res.Status != scoutv1.ApplyManifestResponse_FAILED {
		t.Errorf("status %v, want FAILED", res.Status)
	}
	if res.Reason != string(metav1.StatusReasonAlreadyExists) {
		t.Errorf("reason %q, want AlreadyExists", res.Reason)
	}
	if res.Action == scoutv1.ResourceApplyResult_CREATED {
		t.Error("a failed create must not report CREATED")
	}
	got, err := client.Resource(podsGVR).Namespace("default").Get(context.Background(), "p1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetLabels()["owner"] != "someone-else" {
		t.Errorf("the existing object changed: labels %v", got.GetLabels())
	}
}

// TestFieldErrors_FromValidationCauses: an Invalid refusal carries its causes as
// field_errors; other failures carry none.
func TestFieldErrors_FromValidationCauses(t *testing.T) {
	handler := createTestHandler()
	client := newFakeDynamicClient()
	invalid := apierrors.NewInvalid(schema.GroupKind{Kind: "Pod"}, "p1", field.ErrorList{
		field.Required(field.NewPath("spec", "containers").Index(0).Child("image"), ""),
	})
	client.PrependReactor("create", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, invalid
	})

	res, err := handler.applyResourceWithResult(context.Background(), "test-cluster", client,
		createTestPod("p1", "default", nil), "scout-form", true, false, scoutv1.ApplyMode_CREATE, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reason != string(metav1.StatusReasonInvalid) {
		t.Errorf("reason %q", res.Reason)
	}
	if len(res.FieldErrors) != 1 {
		t.Fatalf("field errors %v, want one", res.FieldErrors)
	}
	cause := res.FieldErrors[0]
	if cause.Field != "spec.containers[0].image" || cause.Type != string(metav1.CauseTypeFieldValueRequired) || cause.Message == "" {
		t.Errorf("cause %+v", cause)
	}

	if got := buildFieldCauses(apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p1", nil)); got != nil {
		t.Errorf("a refusal without causes yields none, got %v", got)
	}
}

// TestApplyMode_UnknownIsRefusedBeforeAnyDocument: an unknown mode is a request
// error, never applied as SSA.
func TestApplyMode_UnknownIsRefusedBeforeAnyDocument(t *testing.T) {
	for _, mode := range []scoutv1.ApplyMode{
		scoutv1.ApplyMode_SERVER_SIDE_APPLY, scoutv1.ApplyMode_UPDATE, scoutv1.ApplyMode_CREATE,
	} {
		if !IsKnownApplyMode(mode) {
			t.Errorf("%v must be known", mode)
		}
	}
	unknown := scoutv1.ApplyMode(42)
	if IsKnownApplyMode(unknown) {
		t.Error("42 must be unknown")
	}
	err := validateApplyManifestRequest(&scoutv1.ApplyManifestRequest{
		ClusterId: "c", Manifest: "kind: Pod", Mode: unknown,
	})
	if err == nil {
		t.Fatal("an unknown mode must fail validation")
	}

	// The per-document switch never falls back to SSA either.
	client := newFakeDynamicClient()
	_, _, err = applyResourceByMode(context.Background(), client.Resource(podsGVR).Namespace("default"),
		createTestPod("p1", "default", nil), "p1", "scout", false, unknown, metav1.PatchOptions{},
		scoutv1.ResourceApplyResult_ACTION_UNSPECIFIED)
	if err == nil {
		t.Error("applyResourceByMode must refuse an unknown mode")
	}
	if len(client.Actions()) != 0 {
		t.Errorf("no API call for an unknown mode, got %v", client.Actions())
	}
}

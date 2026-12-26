// Package operations — unit tests for applyResourceWithResult, the per-document
// wrapper around applyResource that builds the proto ResourceApplyResult.
//
// These cover the parts that need NO live cluster but were previously only
// exercised by the integration matrix:
//   - UPDATE-mode error propagation (S1): missing-RV + optimistic-lock conflict
//     must surface as the second (typed) return so the service maps them to
//     gRPC status codes (InvalidArgument / Aborted) instead of a silent FAILED.
//   - S2 conflict-detail wiring: a force=false SSA conflict stays a FAILED
//     response (second return nil) while conflicts[] is populated from the typed
//     *StatusError — field_path STRICT, manager BEST-EFFORT, and the HARD
//     INVARIANT that an empty manager never flips FAILED→SUCCESS.
//
// The apiserver conflict shape is simulated with a fake-client reactor returning
// a synthetic *apierrors.StatusError; the real apiserver shape is validated by
// the integration matrix (APPLY-018/019).
package operations

import (
	"context"
	"fmt"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// conflictStatusError builds a synthetic apiserver SSA-conflict StatusError with
// the given field path and a message that does/doesn't carry the manager name.
func conflictStatusError(field, message string) *apierrors.StatusError {
	return &apierrors.StatusError{ErrStatus: metav1.Status{
		Status:  metav1.StatusFailure,
		Reason:  metav1.StatusReasonConflict,
		Code:    409,
		Message: message,
		Details: &metav1.StatusDetails{
			Causes: []metav1.StatusCause{{
				Type:    metav1.CauseType("FieldManagerConflict"),
				Field:   field,
				Message: message,
			}},
		},
	}}
}

// TestApplyResourceWithResult_updateMissingRV_propagates: UPDATE mode without a
// resourceVersion returns FAILED AND a non-nil typed error (so the service maps
// it to InvalidArgument). No apiserver Update call is made.
func TestApplyResourceWithResult_updateMissingRV_propagates(t *testing.T) {
	handler := createTestHandler()
	client := newFakeDynamicClient()
	pod := createTestPod("p1", "default", nil) // no resourceVersion set

	res, err := handler.applyResourceWithResult(
		context.Background(), "test-cluster", client, pod, "scout", false, false, scoutv1.ApplyMode_UPDATE, false, 0,
	)

	if err == nil {
		t.Fatal("UPDATE missing-resourceVersion must propagate a non-nil error")
	}
	if !strings.Contains(err.Error(), "resourceVersion is required") {
		t.Errorf("expected missing-RV error, got: %v", err)
	}
	if res.Status != scoutv1.ApplyManifestResponse_FAILED {
		t.Errorf("expected FAILED status, got %v", res.Status)
	}
}

// TestApplyResourceWithResult_updateConflict_propagatesOptimisticLock: an
// apiserver Conflict on UPDATE is wrapped as an optimistic-lock error and
// propagated (second return non-nil) so the service maps it to Aborted.
func TestApplyResourceWithResult_updateConflict_propagatesOptimisticLock(t *testing.T) {
	handler := createTestHandler()
	pod := createTestPod("p1", "default", nil)
	pod.SetResourceVersion("3")
	client := newFakeDynamicClient(pod)
	client.PrependReactor("update", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "pods"}, "p1", fmt.Errorf("stale"))
	})

	in := createTestPod("p1", "default", nil)
	in.SetResourceVersion("3")
	res, err := handler.applyResourceWithResult(
		context.Background(), "test-cluster", client, in, "scout", false, false, scoutv1.ApplyMode_UPDATE, false, 0,
	)

	if err == nil {
		t.Fatal("UPDATE optimistic-lock conflict must propagate a non-nil error (→ Aborted)")
	}
	if !strings.Contains(err.Error(), "optimistic lock") {
		t.Errorf("expected optimistic-lock conflict error, got: %v", err)
	}
	if res.Status != scoutv1.ApplyManifestResponse_FAILED {
		t.Errorf("expected FAILED status, got %v", res.Status)
	}
}

// TestApplyResourceWithResult_ssaConflict_buildsDetail: a force=false SSA
// conflict must NOT propagate a gRPC error (second return nil) but must produce a
// FAILED result carrying conflicts[] with STRICT field_path and BEST-EFFORT
// manager parsed from the message.
func TestApplyResourceWithResult_ssaConflict_buildsDetail(t *testing.T) {
	handler := createTestHandler()
	pod := createTestPod("p1", "default", nil)
	pod.SetResourceVersion("7")
	client := newFakeDynamicClient(pod)
	client.PrependReactor("patch", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, conflictStatusError(
			".spec.replicas",
			`Apply failed with 1 conflict: conflict with "fake-hpa-controller" using apps/v1`,
		)
	})

	res, err := handler.applyResourceWithResult(
		context.Background(), "test-cluster", client, pod, "scout", false, false, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, 0,
	)

	if err != nil {
		t.Fatalf("SSA force=false conflict must stay a FAILED response (no gRPC error), got: %v", err)
	}
	if res.Status != scoutv1.ApplyManifestResponse_FAILED {
		t.Fatalf("expected FAILED status, got %v", res.Status)
	}
	if len(res.Conflicts) != 1 {
		t.Fatalf("expected 1 conflict detail, got %d", len(res.Conflicts))
	}
	if res.Conflicts[0].FieldPath != ".spec.replicas" {
		t.Errorf("field_path = %q, want '.spec.replicas' (STRICT from Details.Causes)", res.Conflicts[0].FieldPath)
	}
	if res.Conflicts[0].Manager != "fake-hpa-controller" {
		t.Errorf("manager = %q, want 'fake-hpa-controller' (best-effort from message)", res.Conflicts[0].Manager)
	}
	if res.Reason != string(metav1.StatusReasonConflict) {
		t.Errorf("reason = %q, want %q", res.Reason, metav1.StatusReasonConflict)
	}
}

// TestApplyResourceWithResult_reason: a FAILED result carries the
// typed metav1.StatusReason of the apiserver error, so the client decides on
// Forbidden / NotFound / Invalid without parsing error_message. An error with
// no Kubernetes status leaves the reason empty.
func TestApplyResourceWithResult_reason(t *testing.T) {
	pods := schema.GroupResource{Resource: "pods"}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"forbidden", apierrors.NewForbidden(pods, "p1", fmt.Errorf("user cannot patch")), string(metav1.StatusReasonForbidden)},
		{"not found", apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "ns-missing"), string(metav1.StatusReasonNotFound)},
		{"invalid", apierrors.NewInvalid(schema.GroupKind{Kind: "Pod"}, "p1", nil), string(metav1.StatusReasonInvalid)},
		{"no status", fmt.Errorf("connection reset by peer"), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := createTestHandler()
			client := newFakeDynamicClient()
			client.PrependReactor("patch", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, tc.err
			})

			res, err := handler.applyResourceWithResult(
				context.Background(), "test-cluster", client, createTestPod("p1", "default", nil),
				"scout", true, false, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, 0,
			)

			if err != nil {
				t.Fatalf("SSA failure must stay a FAILED response (no gRPC error), got: %v", err)
			}
			if res.Status != scoutv1.ApplyManifestResponse_FAILED {
				t.Fatalf("expected FAILED status, got %v", res.Status)
			}
			if res.Reason != tc.want {
				t.Errorf("reason = %q, want %q", res.Reason, tc.want)
			}
		})
	}
}

// TestApplyResourceWithResult_successHasNoReason: a successful apply leaves
// the reason empty. The fake client cannot create through an apply patch, so a
// reactor returns the object the way the apiserver would.
func TestApplyResourceWithResult_successHasNoReason(t *testing.T) {
	handler := createTestHandler()
	client := newFakeDynamicClient()
	client.PrependReactor("patch", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		obj := createTestPod("p1", "default", nil)
		obj.SetResourceVersion("1")
		return true, obj, nil
	})

	res, err := handler.applyResourceWithResult(
		context.Background(), "test-cluster", client, createTestPod("p1", "default", nil),
		"scout", true, false, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, 0,
	)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status == scoutv1.ApplyManifestResponse_FAILED {
		t.Fatalf("expected a non-FAILED status, got %v (%s)", res.Status, res.ErrorMessage)
	}
	if res.Reason != "" {
		t.Errorf("reason = %q, want empty on success", res.Reason)
	}
}

// TestApplyResourceWithResult_ssaConflict_emptyManagerStaysFailed pins the HARD
// INVARIANT: when the manager cannot be parsed from the message, conflicts[] is
// still emitted with manager="" and the status STAYS FAILED — an empty manager
// must never flip FAILED→SUCCESS.
func TestApplyResourceWithResult_ssaConflict_emptyManagerStaysFailed(t *testing.T) {
	handler := createTestHandler()
	pod := createTestPod("p1", "default", nil)
	pod.SetResourceVersion("7")
	client := newFakeDynamicClient(pod)
	client.PrependReactor("patch", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		// Message WITHOUT the `conflict with "X"` pattern → manager parse misses.
		return true, nil, conflictStatusError(".spec.replicas", "Apply failed with 1 conflict on .spec.replicas")
	})

	res, err := handler.applyResourceWithResult(
		context.Background(), "test-cluster", client, pod, "scout", false, false, scoutv1.ApplyMode_SERVER_SIDE_APPLY, false, 0,
	)

	if err != nil {
		t.Fatalf("unexpected gRPC error: %v", err)
	}
	if res.Status != scoutv1.ApplyManifestResponse_FAILED {
		t.Errorf("status must STAY FAILED with an empty manager, got %v", res.Status)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0].Manager != "" {
		t.Errorf("expected one conflict with empty manager, got %+v", res.Conflicts)
	}
	if res.Conflicts[0].FieldPath != ".spec.replicas" {
		t.Errorf("field_path must still be strict, got %q", res.Conflicts[0].FieldPath)
	}
}

// TestApplyResourceWithResult_updateSuccess: a successful UPDATE maps to a
// SUCCESS result with the bumped resourceVersion and the correct document_index.
//
// The fake client does not bump resourceVersion on Update (a real apiserver
// does), and an unchanged resourceVersion would be reported UNCHANGED by the
// idempotency check. A reactor returns the updated object with a bumped RV to
// emulate the apiserver and exercise the genuine SUCCESS-mapping branch.
func TestApplyResourceWithResult_updateSuccess(t *testing.T) {
	handler := createTestHandler()
	seed := createTestPod("p1", "default", nil)
	seed.SetResourceVersion("5")
	client := newFakeDynamicClient(seed)
	client.PrependReactor("update", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := action.(k8stesting.UpdateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
		obj.SetResourceVersion("6") // emulate apiserver bumping the RV on a real change
		return true, obj, nil
	})

	in := createTestPod("p1", "default", map[string]string{"x": "y"})
	in.SetResourceVersion("5")
	res, err := handler.applyResourceWithResult(
		context.Background(), "test-cluster", client, in, "scout", false, false, scoutv1.ApplyMode_UPDATE, false, 2,
	)

	if err != nil {
		t.Fatalf("UPDATE should succeed, got: %v", err)
	}
	if res.Status != scoutv1.ApplyManifestResponse_SUCCESS {
		t.Errorf("expected SUCCESS status, got %v", res.Status)
	}
	if res.DocumentIndex != 2 {
		t.Errorf("expected document_index 2, got %d", res.DocumentIndex)
	}
	if res.ResourceVersion == "" {
		t.Error("expected non-empty resource_version after a successful update")
	}
}

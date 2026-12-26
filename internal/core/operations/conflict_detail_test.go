// Package operations — unit tests for the conflict-detail helpers.
//
// buildConflicts extracts STRICT field_path from Details.Causes[].Field and a
// BEST-EFFORT manager parsed from the free-text message. HARD INVARIANT: an
// empty manager is tolerated and never affects status (status stays FAILED).
package operations

import (
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestParseManagerFromMessage(t *testing.T) {
	tests := []struct {
		name string
		msg  string
		want string
	}{
		{"quoted manager present", `Apply failed with 1 conflict: conflict with "kubectl-external" using v1`, "kubectl-external"},
		{"different manager", `conflict with "scout-controller" using apps/v1: .spec.replicas`, "scout-controller"},
		{"no manager parseable", "Operation cannot be fulfilled: the object has been modified", ""},
		{"empty message", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseManagerFromMessage(tt.msg); got != tt.want {
				t.Errorf("parseManagerFromMessage(%q) = %q, want %q", tt.msg, got, tt.want)
			}
		})
	}
}

// TestBuildConflicts_fieldPathStrict_managerBestEffort verifies field_path is
// taken verbatim from Details.Causes[].Field (STRICT) and manager, best-effort,
// from the same cause: the message as an apiserver words two owners in one
// conflict.
func TestBuildConflicts_fieldPathStrict_managerBestEffort(t *testing.T) {
	se := &apierrors.StatusError{ErrStatus: metav1.Status{
		Reason: metav1.StatusReasonConflict,
		Message: "Apply failed with 2 conflicts: conflicts with \"kubectl-external\" using apps/v1:\n- .spec.replicas\n" +
			"conflicts with \"argocd-controller\":\n- .spec.template.spec.containers[0].image",
		Details: &metav1.StatusDetails{
			Causes: []metav1.StatusCause{
				{Field: ".spec.replicas", Message: `conflict with "kubectl-external" using apps/v1`},
				{Field: ".spec.template.spec.containers[0].image", Message: `conflict with "argocd-controller"`},
			},
		},
	}}
	wrapped := fmt.Errorf("failed to apply resource: %w", se)

	conflicts := buildConflicts(wrapped)
	if len(conflicts) != 2 {
		t.Fatalf("expected 2 conflicts, got %d", len(conflicts))
	}
	if conflicts[0].FieldPath != ".spec.replicas" {
		t.Errorf("field_path[0] = %q, want '.spec.replicas' (STRICT)", conflicts[0].FieldPath)
	}
	if conflicts[1].FieldPath != ".spec.template.spec.containers[0].image" {
		t.Errorf("field_path[1] = %q (STRICT)", conflicts[1].FieldPath)
	}
	// manager is best-effort; here it parses, but an empty value would be fine.
	if conflicts[0].Manager != "kubectl-external" {
		t.Errorf("manager = %q, want 'kubectl-external' (best-effort)", conflicts[0].Manager)
	}
	if conflicts[1].Manager != "argocd-controller" {
		t.Errorf("manager[1] = %q, want 'argocd-controller': each field has its own owner", conflicts[1].Manager)
	}
}

// TestBuildConflicts_emptyManagerTolerated asserts that when no manager can be
// parsed, buildConflicts still returns the conflicts with empty Manager — and an
// empty manager NEVER flips status (the result that owns these stays FAILED, set
// independently in applyResourceWithResult).
func TestBuildConflicts_emptyManagerTolerated(t *testing.T) {
	se := apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, "cfg", fmt.Errorf("the object has been modified"))
	se.ErrStatus.Details = &metav1.StatusDetails{
		Causes: []metav1.StatusCause{{Field: ".data.key"}},
	}

	conflicts := buildConflicts(se)
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %d", len(conflicts))
	}
	if conflicts[0].Manager != "" {
		t.Errorf("expected empty manager (no parseable name), got %q", conflicts[0].Manager)
	}
	if conflicts[0].FieldPath != ".data.key" {
		t.Errorf("field_path = %q, want '.data.key'", conflicts[0].FieldPath)
	}
}

// TestBuildConflicts_nonConflictReturnsNil asserts a non-StatusError or a
// StatusError without Details yields nil (no spurious conflicts).
func TestBuildConflicts_nonConflictReturnsNil(t *testing.T) {
	if got := buildConflicts(fmt.Errorf("plain error")); got != nil {
		t.Errorf("expected nil for non-StatusError, got %v", got)
	}
	// A StatusError with explicitly nil Details must yield nil.
	seNoDetails := &apierrors.StatusError{ErrStatus: metav1.Status{
		Reason:  metav1.StatusReasonConflict,
		Details: nil,
	}}
	if got := buildConflicts(seNoDetails); got != nil {
		t.Errorf("expected nil when Details is nil, got %v", got)
	}
}

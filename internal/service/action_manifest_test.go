// Package service — unit tests for ApplyManifest error mapping.
//
// Covers the rewired conflict mapping: mapApplyManifestError uses
// apierrors.IsConflict (unwrapping %w chains) rather than a string match, so a
// genuine handler-level conflict maps to codes.AlreadyExists while a wrapped
// non-conflict error is NOT misclassified.
//
// The force=false conflict-detail wiring (buildConflicts / parseManagerFromMessage)
// lives in the operations package (co-located with the typed-error threading) and
// is unit-tested there (operations/conflict_detail_test.go).
package service

import (
	"errors"
	"fmt"
	"net/url"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// newConflictStatusError builds a *StatusError carrying field-conflict causes,
// mirroring what client-go returns from an apiserver SSA conflict.
func newConflictStatusError(field string) *apierrors.StatusError {
	se := apierrors.NewConflict(schema.GroupResource{Resource: "deployments"}, "nginx", fmt.Errorf("apply conflict"))
	se.ErrStatus.Details = &metav1.StatusDetails{
		Causes: []metav1.StatusCause{
			{Type: metav1.CauseTypeFieldManagerConflict, Field: field, Message: `conflict with "kubectl-external"`},
		},
	}
	return se
}

// TestMapApplyManifestError_wrappedConflict asserts a WRAPPED *StatusError
// conflict is detected via apierrors.IsConflict (not string match) and maps to
// codes.AlreadyExists (the defensive fallback for a handler-level conflict).
func TestMapApplyManifestError_wrappedConflict(t *testing.T) {
	s := &ActionService{}
	conflict := newConflictStatusError(".spec.replicas")
	wrapped := fmt.Errorf("failed to apply resource: %w", conflict)

	if !apierrors.IsConflict(wrapped) {
		t.Fatal("precondition: wrapped error must be IsConflict-detectable")
	}

	err := s.mapApplyManifestError(wrapped, "prod")
	if status.Code(err) != codes.AlreadyExists {
		t.Errorf("expected codes.AlreadyExists for wrapped conflict, got %v", status.Code(err))
	}
}

// TestMapApplyManifestError_wrappedNonConflict asserts a wrapped generic error is
// NOT misclassified as a conflict and falls through to codes.Internal.
func TestMapApplyManifestError_wrappedNonConflict(t *testing.T) {
	s := &ActionService{}
	wrapped := fmt.Errorf("failed to apply resource: %w", fmt.Errorf("etcdserver: request timed out"))

	if apierrors.IsConflict(wrapped) {
		t.Fatal("precondition: wrapped generic error must NOT be IsConflict")
	}

	err := s.mapApplyManifestError(wrapped, "prod")
	if status.Code(err) != codes.Internal {
		t.Errorf("expected codes.Internal for wrapped non-conflict, got %v", status.Code(err))
	}
}

// TestMapApplyManifestError_invalidArgument asserts validation errors still map
// to InvalidArgument (regression guard on the non-conflict branches).
func TestMapApplyManifestError_invalidArgument(t *testing.T) {
	s := &ActionService{}
	err := s.mapApplyManifestError(fmt.Errorf("invalid argument: resourceVersion is required for UPDATE"), "prod")
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("expected codes.InvalidArgument, got %v", status.Code(err))
	}
}

// TestManifestMappersClassifySentinelsBeforeText asserts that a Scout sentinel
// whose text holds a rule word ("…was invalidated") keeps its own code in both
// manifest mappers.
func TestManifestMappersClassifySentinelsBeforeText(t *testing.T) {
	s := &ActionService{}
	invalidated := fmt.Errorf("apply: %w", errTestTunnelInvalidated)
	if got := status.Code(s.mapApplyManifestError(invalidated, "prod")); got != codes.Unavailable {
		t.Errorf("ApplyManifest invalidated credential = %v, want Unavailable", got)
	}
	if got := status.Code(s.mapGetManifestError(invalidated, "prod")); got != codes.Unavailable {
		t.Errorf("GetManifest invalidated credential = %v, want Unavailable", got)
	}
	if got := status.Code(s.mapGetManifestError(fmt.Errorf("get: %w", errTestCredentialUnavailable), "prod")); got != codes.Unavailable {
		t.Errorf("GetManifest unavailable credential = %v, want Unavailable", got)
	}
	// An unreachable remote cluster fails live discovery with "not found" in
	// the text around a transport error; it used to read as NotFound.
	tunnel := &url.Error{Op: "Get", URL: "https://r-1.tunnel.svc:443/apis", Err: errors.New("dial remote cluster through tunnel: dial timeout")}
	discovery := fmt.Errorf(`failed to parse resource type "discovery.k8s.io.endpointslices": not found in Discovery cache, static fallback, or live Discovery API: %w`, tunnel)
	if got := status.Code(s.mapGetManifestError(discovery, "remote-449c19fd-50ce-488f-beb0-1176135ac909")); got != codes.Unavailable {
		t.Errorf("GetManifest discovery over a dead tunnel = %v, want Unavailable", got)
	}
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p", errors.New("namespace not found in the allow list"))
	if got := status.Code(s.mapGetManifestError(forbidden, "prod")); got != codes.PermissionDenied {
		t.Errorf("GetManifest typed forbidden that mentions not found = %v, want PermissionDenied", got)
	}
}

// TestMapApplyManifestError_updateOptimisticLockAborted asserts the S1 UPDATE
// optimistic-lock conflict (wrapped typed *StatusError carrying the "optimistic
// lock" signature) maps to codes.Aborted — NOT codes.AlreadyExists (which is the
// defensive SSA single-resource fallback). Pins the APPLY-015 contract at the unit
// level (the integration test needs a live cluster).
func TestMapApplyManifestError_updateOptimisticLockAborted(t *testing.T) {
	s := &ActionService{}
	conflict := newConflictStatusError(".data.key1")
	// Mirror the exact wrap the UPDATE branch produces (apply.go).
	wrapped := fmt.Errorf("conflict: optimistic lock failed on UPDATE: %w", conflict)

	if !apierrors.IsConflict(wrapped) {
		t.Fatal("precondition: wrapped UPDATE conflict must be IsConflict-detectable")
	}

	err := s.mapApplyManifestError(wrapped, "prod")
	if status.Code(err) != codes.Aborted {
		t.Errorf("expected codes.Aborted for UPDATE optimistic-lock conflict, got %v", status.Code(err))
	}
}

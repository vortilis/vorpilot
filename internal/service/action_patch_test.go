// Package service — unit tests for PatchResource error mapping.
//
// Covers mapPatchResourceError: the error → gRPC status classifier
// for the PatchResource RPC. The handler/RPC flow itself needs a live
// dynamic client and is covered by integration tests against a real cluster;
// this isolates the mapping table so each
// branch (NotFound / PermissionDenied / Aborted / InvalidArgument / Internal)
// is pinned at the unit level, and so are the typed errors and Scout sentinels
// that k8sstatus classifies before any text rule.
package service

import (
	"errors"
	"fmt"
	"net/url"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// TestMapPatchResourceError covers every branch of the mapPatchResourceError
// classifier — the substrings it keys on and the default fall-through.
func TestMapPatchResourceError(t *testing.T) {
	s := &ActionService{}

	tests := []struct {
		name string
		err  error
		want codes.Code
	}{
		{"not found -> NotFound", fmt.Errorf("deployments.apps \"nginx\" not found"), codes.NotFound},
		{"forbidden -> PermissionDenied", fmt.Errorf("patch is forbidden: User cannot patch"), codes.PermissionDenied},
		{"unauthorized -> PermissionDenied", fmt.Errorf("request is unauthorized"), codes.PermissionDenied},
		{"conflict -> Aborted", fmt.Errorf("Operation cannot be fulfilled: the object has been modified: conflict"), codes.Aborted},
		{"required -> InvalidArgument", fmt.Errorf("patch body is required"), codes.InvalidArgument},
		{"invalid -> InvalidArgument", fmt.Errorf("invalid JSON patch"), codes.InvalidArgument},
		{"exceeds maximum -> InvalidArgument", fmt.Errorf("patch size exceeds maximum allowed (1MB)"), codes.InvalidArgument},
		{"unknown -> Internal", fmt.Errorf("etcdserver: request timed out"), codes.Internal},
		// A typed cluster 401 is neither sign-out nor missing RBAC (k8sstatus).
		{"typed 401 -> FailedPrecondition", apierrors.NewUnauthorized("token expired"), codes.FailedPrecondition},
		{"transport -> Unavailable", &url.Error{Op: "Patch", URL: "https://r-1.tunnel.svc:443", Err: errors.New("dial remote cluster through tunnel: dial timeout")}, codes.Unavailable},
		// Sentinels and typed statuses win over the words in their text.
		{"invalidated tunnel credential -> Unavailable, not an invalid argument", fmt.Errorf("patch: %w", errTestTunnelInvalidated), codes.Unavailable},
		{"unavailable access credential -> Unavailable", fmt.Errorf("resolve: %w", errTestCredentialUnavailable), codes.Unavailable},
		{"typed forbidden that mentions not found -> PermissionDenied", apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p", errors.New("namespace not found in the allow list")), codes.PermissionDenied},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := status.Code(s.mapPatchResourceError(tt.err, "prod"))
			if got != tt.want {
				t.Errorf("mapPatchResourceError(%q) code = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// TestMapPatchResourceError_orderingNotFoundBeforeForbidden guards the branch
// ordering: a message that mentions "not found" must not be reclassified by a
// later, broader substring. NotFound is checked first and must win.
func TestMapPatchResourceError_orderingNotFoundBeforeForbidden(t *testing.T) {
	s := &ActionService{}
	// Contrived message hitting "not found" first; must map to NotFound.
	err := s.mapPatchResourceError(fmt.Errorf("resource not found (was previously forbidden)"), "prod")
	if status.Code(err) != codes.NotFound {
		t.Errorf("expected NotFound to win ordering, got %v", status.Code(err))
	}
}

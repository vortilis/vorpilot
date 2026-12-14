// k8sstatus_test.go pins the mapper's own rules without any access provider:
// the clusteraccess categories, a visibility policy not loaded yet
// wherever it sits in the chain, where plugged-in classifiers run
// (after the core's sentinels, before status, API and transport rules), that
// SetClassifiers replaces rather than adds, the fallback, that a cluster 401 is
// neither a sign-out nor missing RBAC, which 401 is a rejected credential (and
// that the client matches the same text for it), and that a hidden cluster maps
// like an absent context. The full table with the real classifiers lives in an
// extension, which plugs them in.
package k8sstatus

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/kubernetes"
)

const (
	directCluster = "prod"
	remoteCluster = "remote-449c19fd-50ce-488f-beb0-1176135ac909"
)

// withClassifiers plugs cs in for one test and restores an empty set after it.
func withClassifiers(t *testing.T, cs ...Classifier) {
	t.Helper()
	SetClassifiers(cs...)
	t.Cleanup(func() { SetClassifiers() })
}

func TestCode_ClusterAccessCategories(t *testing.T) {
	withClassifiers(t)
	revoked := clusteraccess.Mark(clusteraccess.ErrRevoked, "credential revoked")
	unavailable := clusteraccess.Mark(clusteraccess.ErrUnavailable, "credential unavailable")
	exhausted := clusteraccess.Mark(clusteraccess.ErrExhausted, "no free slot")
	for _, tt := range []struct {
		name string
		err  error
		want codes.Code
	}{
		{"revoked", fmt.Errorf("resolve: %w", revoked), codes.PermissionDenied},
		{"unavailable", unavailable, codes.Unavailable},
		{"exhausted", exhausted, codes.ResourceExhausted},
		{"revoked inside a discovery failure", fmt.Errorf("%w: %w", kubernetes.ErrDiscoveryUnavailable, revoked), codes.PermissionDenied},
		{"registry status behind an unavailable credential", errors.Join(unavailable, status.Error(codes.PermissionDenied, "denied")), codes.Unavailable},
		{"rejected Scout credential behind an unavailable one", errors.Join(unavailable, status.Error(codes.Unauthenticated, "rejected")), codes.Unavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Code(tt.err, remoteCluster, codes.Internal); got != tt.want {
				t.Fatalf("Code() = %s, want %s", got, tt.want)
			}
		})
	}
}

// TestCode_VisibilityNotLoadedIsUnavailable: a visibility policy not loaded is
// Unavailable with no classifier plugged in, wherever it sits in the chain —
// inside a discovery failure or beside a gRPC status included. Joined with a
// revoked credential the earlier category wins.
func TestCode_VisibilityNotLoadedIsUnavailable(t *testing.T) {
	withClassifiers(t)
	notLoaded := clusteraccess.ErrVisibilityNotLoaded
	cases := map[string]error{
		"bare":    notLoaded,
		"wrapped": fmt.Errorf("cluster %q: %w", directCluster, notLoaded),
		"inside a discovery failure": fmt.Errorf("resolve resource type %q for cluster %s: %w: %w",
			"widgets", directCluster, kubernetes.ErrDiscoveryUnavailable, notLoaded),
		"beside a status": fmt.Errorf("%w: %w", status.Error(codes.InvalidArgument, "x"), notLoaded),
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			if got := Code(err, directCluster, codes.Internal); got != codes.Unavailable {
				t.Fatalf("Code = %s, want Unavailable", got)
			}
			if code, ok := Known(err, directCluster); !ok || code != codes.Unavailable {
				t.Fatalf("Known = %s,%v, want Unavailable,true", code, ok)
			}
		})
	}
	joined := errors.Join(notLoaded, clusteraccess.Mark(clusteraccess.ErrRevoked, "credential revoked"))
	if got := Code(joined, directCluster, codes.Internal); got != codes.PermissionDenied {
		t.Fatalf("joined with a revoked credential: Code = %s, want PermissionDenied", got)
	}
}

func TestClassifiers_RunAfterSentinelsBeforeStatusAndReplace(t *testing.T) {
	plugged := errors.New("plugged error")
	classify := func(err error, _ string) (codes.Code, bool) {
		if errors.Is(err, plugged) {
			return codes.ResourceExhausted, true
		}
		return codes.OK, false
	}
	withClassifiers(t, classify)

	// Before a status in the same chain…
	if got := Code(errors.Join(plugged, status.Error(codes.InvalidArgument, "x")), directCluster, codes.Internal); got != codes.ResourceExhausted {
		t.Fatalf("classifier vs status = %s, want ResourceExhausted", got)
	}
	// …after cancellation and the clusteraccess categories.
	revoked := clusteraccess.Mark(clusteraccess.ErrRevoked, "revoked")
	if got := Code(errors.Join(plugged, revoked), directCluster, codes.Internal); got != codes.PermissionDenied {
		t.Fatalf("category vs classifier = %s, want PermissionDenied", got)
	}
	if code, ok := Known(plugged, directCluster); !ok || code != codes.ResourceExhausted {
		t.Fatalf("Known(plugged) = %s %v", code, ok)
	}

	// SetClassifiers replaces the set: the plugged error is unknown again.
	SetClassifiers()
	if code, ok := Known(plugged, directCluster); ok {
		t.Fatalf("after replacing the set Known(plugged) = %s, want not recognized", code)
	}
}

func TestCode_CoreRules(t *testing.T) {
	withClassifiers(t)
	pods := schema.GroupResource{Resource: "pods"}
	for _, tt := range []struct {
		name string
		err  error
		want codes.Code
	}{
		{"nil", nil, codes.OK},
		{"existing status keeps its code", status.Error(codes.FailedPrecondition, "cluster not ready"), codes.FailedPrecondition},
		{"forbidden", apierrors.NewForbidden(pods, "p", errors.New("denied")), codes.PermissionDenied},
		{"cluster context missing", kubernetes.ErrClusterContextNotFound, codes.NotFound},
		{"type not served", fmt.Errorf("%w: %q", kubernetes.ErrResourceTypeNotFound, "widgets"), codes.NotFound},
		{"unrecognized", errors.New("boom"), codes.Internal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Code(tt.err, directCluster, codes.Internal); got != tt.want {
				t.Fatalf("Code() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestCodeUsesFallbackOnlyForUnrecognizedErrors(t *testing.T) {
	withClassifiers(t)
	if got := Code(errors.New("boom"), directCluster, codes.NotFound); got != codes.NotFound {
		t.Fatalf("unrecognized error = %s, want the fallback", got)
	}
	if got := Code(apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p", errors.New("denied")), directCluster, codes.NotFound); got != codes.PermissionDenied {
		t.Fatalf("forbidden with a fallback = %s, want PermissionDenied", got)
	}
}

func TestKnownReportsOnlyRecognizedErrors(t *testing.T) {
	withClassifiers(t)
	for _, err := range []error{nil, errors.New("credential was invalid in some other way"), status.Error(codes.Unknown, "opaque")} {
		if code, ok := Known(err, remoteCluster); ok {
			t.Fatalf("Known(%v) = %s, want not recognized", err, code)
		}
	}
}

func TestClusterUnauthorizedIsNeitherSignOutNorMissingRBAC(t *testing.T) {
	withClassifiers(t)
	for _, cluster := range []string{"", directCluster, remoteCluster} {
		got := Code(apierrors.NewUnauthorized("expired"), cluster, codes.Internal)
		if got == codes.Unauthenticated || got == codes.PermissionDenied {
			t.Fatalf("cluster %q: a cluster 401 mapped to %s", cluster, got)
		}
	}
}

// The core knows no remote key: without a classifier every cluster's 401 —
// one named like a remote key included — needs a new sign-in
// (FailedPrecondition); an extension's classifier answers its own remote
// clusters' 401 (Unavailable), in Code and in UnauthorizedCode alike.
func TestUnauthorizedCode_RemoteOnlyThroughAClassifier(t *testing.T) {
	withClassifiers(t)
	for _, cluster := range []string{directCluster, remoteCluster} {
		if got := UnauthorizedCode(cluster); got != codes.FailedPrecondition {
			t.Fatalf("no classifier, %q: %s, want FailedPrecondition", cluster, got)
		}
	}
	withClassifiers(t, func(err error, clusterID string) (codes.Code, bool) {
		if apierrors.IsUnauthorized(err) && clusterID == remoteCluster {
			return codes.Unavailable, true
		}
		return codes.OK, false
	})
	if got := UnauthorizedCode(remoteCluster); got != codes.Unavailable {
		t.Fatalf("remote cluster's 401 = %s, want Unavailable", got)
	}
	if got := Code(apierrors.NewUnauthorized("expired"), remoteCluster, codes.Internal); got != codes.Unavailable {
		t.Fatalf("Code of a remote cluster's 401 = %s, want Unavailable", got)
	}
	if got := UnauthorizedCode(directCluster); got != codes.FailedPrecondition {
		t.Fatalf("direct cluster's 401 = %s, want FailedPrecondition", got)
	}
}

// Only a 401 that Code makes FailedPrecondition is a rejected credential: a
// remote cluster's 401 (Unavailable, retried), a cluster not ready yet
// (FailedPrecondition of its own) and a refusal of RBAC are not.
func TestCredentialsRejected(t *testing.T) {
	withClassifiers(t, func(err error, clusterID string) (codes.Code, bool) {
		if apierrors.IsUnauthorized(err) && clusterID == remoteCluster {
			return codes.Unavailable, true
		}
		return codes.OK, false
	})
	notReady := status.Error(codes.FailedPrecondition, "cluster is not ready for resource access")
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "web", errors.New("denied"))
	for _, tc := range []struct {
		name    string
		err     error
		cluster string
		want    bool
	}{
		{"direct 401", apierrors.NewUnauthorized("expired"), directCluster, true},
		{"wrapped direct 401", fmt.Errorf("failed to get containers: %w", apierrors.NewUnauthorized("expired")), directCluster, true},
		{"Unauthenticated in the chain", fmt.Errorf("credential: %w", status.Error(codes.Unauthenticated, "token")), directCluster, true},
		{"remote 401", apierrors.NewUnauthorized("stale"), remoteCluster, false},
		{"not ready", notReady, directCluster, false},
		{"forbidden", forbidden, directCluster, false},
		{"nil", nil, directCluster, false},
	} {
		if got := CredentialsRejected(tc.err, tc.cluster); got != tc.want {
			t.Errorf("%s: CredentialsRejected = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The VorP client tells a rejected credential from a cluster not ready yet by
// this text; its copy must be the same.
func TestClusterCredentialsRejected_MatchesTheFrontend(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "services", "adapters", "logStreamErrors.ts"))
	if err != nil {
		t.Fatal(err)
	}
	want := "export const CLUSTER_CREDENTIALS_REJECTED = '" + ClusterCredentialsRejected + "'"
	if !strings.Contains(string(data), want) {
		t.Fatalf("logStreamErrors.ts does not hold %q", want)
	}
}

func TestCode_HiddenClusterMapsAsAbsentContext(t *testing.T) {
	withClassifiers(t)
	absent := kubernetes.NewClusterNotFoundError("prod")
	hidden := kubernetes.NewAccessRefusedError("prod")
	for _, clusterID := range []string{"prod", "remote-a"} {
		if got, want := Code(hidden, clusterID, codes.Internal), Code(absent, clusterID, codes.Internal); got != want || got != codes.NotFound {
			t.Fatalf("%s: hidden %s, absent %s, want both NotFound", clusterID, got, want)
		}
	}
	if Errorf(hidden, "prod", "x: %v", hidden).Error() != Errorf(absent, "prod", "x: %v", absent).Error() {
		t.Fatal("hidden and absent produce different statuses")
	}
	// The type resolution wraps either in the same chain (absentClusterError).
	resolve := func(cause error) error {
		return fmt.Errorf("resolve resource type %q for cluster %s: %w: %w", "widgets", "remote-a", kubernetes.ErrDiscoveryUnavailable, cause)
	}
	typeHidden, typeAbsent := resolve(kubernetes.NewAccessRefusedError("remote-a")), resolve(kubernetes.NewClusterNotFoundError("remote-a"))
	if got, want := Code(typeHidden, "remote-a", codes.Internal), Code(typeAbsent, "remote-a", codes.Internal); got != want {
		t.Fatalf("type resolution: hidden %s, absent %s, want the same code", got, want)
	}
}

func TestErrorf(t *testing.T) {
	withClassifiers(t)
	err := Errorf(apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p", errors.New("denied")), directCluster, "failed to list resources: %v", "detail")
	st := status.Convert(err)
	if st.Code() != codes.PermissionDenied || st.Message() != "failed to list resources: detail" {
		t.Fatalf("Errorf() = %s %q", st.Code(), st.Message())
	}
}

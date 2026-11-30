// main_test.go wires k8sstatus before any service test runs: the
// services map errors with k8sstatus, which knows no access provider, so
// an extension plugs in the classifiers of its remote clusters' credentials
// and transport. The core's tests stand in for them with test
// errors: credential errors are clusteraccess-marked and need
// no classifier (errTestCredential*), a transport's own sentinel needs one
// (errTestTunnelInvalidated).
package service

import (
	"errors"
	"os"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/k8sstatus"
)

var (
	// errTestCredentialUnavailable is a remote cluster's credential that
	// cannot be resolved right now.
	errTestCredentialUnavailable = clusteraccess.Mark(clusteraccess.ErrUnavailable, "remote access credential is unavailable")
	// errTestCredentialRevoked is a revoked remote cluster credential.
	errTestCredentialRevoked = clusteraccess.Mark(clusteraccess.ErrRevoked, "access credential epoch is tombstoned")
	// errTestTunnelInvalidated is an extension's own sentinel only its
	// classifier knows.
	errTestTunnelInvalidated = errors.New("remote cluster tunnel credential was invalidated")
)

// testStatusClassifier classifies errTestTunnelInvalidated as the remote
// cluster tunnel's classifier does, and answers a 401 of a remote-* cluster
// (an extension's remote clusters, whose credential rotates) Unavailable.
func testStatusClassifier(err error, clusterID string) (codes.Code, bool) {
	if errors.Is(err, errTestTunnelInvalidated) {
		return codes.Unavailable, true
	}
	if apierrors.IsUnauthorized(err) && strings.HasPrefix(clusterID, "remote-") {
		return codes.Unavailable, true
	}
	return codes.OK, false
}

func TestMain(m *testing.M) {
	k8sstatus.SetClassifiers(testStatusClassifier)
	os.Exit(m.Run())
}

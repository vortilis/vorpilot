// auth_failure_remote_test.go pins the remote-cluster leg of ClassifyAuthFailure
// — a key the installed remote provider owns (shaped "remote-*" here, see
// testRemoteKey) never classifies as sign-in expired and never soft-holds,
// while a direct context of the same name and a provider-less deployment keep
// the credential contract.
package kubernetes

import (
	"errors"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

const testRemoteAuthClusterID = "remote-0b9c6f1e"

func remoteTestForbidden() error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "endpoints"}, "",
		errors.New(`User "system:serviceaccount:vorp:vorp-access" cannot list resource "endpoints"`))
}

// directContractForbidden is a 403 that names no authenticated user, which the
// kubeconfig leg still maps through the credential contract — unlike a
// named-user denial, which is request-local there too — so it tells the
// remote leg (any 403 is request-local) from the kubeconfig leg.
func directContractForbidden() error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: "endpoints"}, "", errors.New("denied"))
}

func remoteTestUnauthorized() error {
	return apierrors.NewUnauthorized("gateway access token rejected")
}

// remoteTestCM builds a ClusterManager whose only kubeconfig/embedded context is a
// direct cluster, with a remote provider installed and a counting informer pool
// so any soft-hold attempt is observable.
func remoteTestCM(t *testing.T) (*ClusterManager, *authProjectionPool) {
	t.Helper()
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1", BearerToken: "token"}, "direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{
		config: &rest.Config{Host: "https://route.remote.test:443"}, handled: true,
	})
	pool := &authProjectionPool{}
	cm.SetDependencies(nil, pool, nil, nil)
	return cm, pool
}

func assertRemoteNotHeld(t *testing.T, cm *ClusterManager, pool *authProjectionPool, id string) {
	t.Helper()
	if pool.suspendCalls != 0 || cm.IsBackgroundPaused(id) || cm.IsNeedsAuth(id) {
		t.Fatalf("remote cluster was soft-held: suspends=%d paused=%v needsAuth=%v",
			pool.suspendCalls, cm.IsBackgroundPaused(id), cm.IsNeedsAuth(id))
	}
}

func TestIsRemoteCluster_Predicate(t *testing.T) {
	provider := &fakeRemoteRestConfigProvider{handled: true}
	withProvider := &ClusterManager{clusters: map[string]*Cluster{"remote-direct": {ID: "remote-direct"}, "prod": {ID: "prod"}}}
	withProvider.SetRemoteRestConfigProvider(provider)
	withoutProvider := &ClusterManager{clusters: map[string]*Cluster{}}

	tests := []struct {
		name string
		cm   *ClusterManager
		id   string
		want bool
	}{
		{name: "nil manager", cm: nil, id: testRemoteAuthClusterID},
		{name: "remote key with provider", cm: withProvider, id: testRemoteAuthClusterID, want: true},
		{name: "direct context of a remote key's name wins", cm: withProvider, id: "remote-direct"},
		{name: "direct context of another shape", cm: withProvider, id: "prod"},
		{name: "unknown key of another shape", cm: withProvider, id: "staging"},
		{name: "prefix is case sensitive", cm: withProvider, id: "REMOTE-upper"},
		{name: "bare prefix is not a key", cm: withProvider, id: "remote-"},
		{name: "no provider", cm: withoutProvider, id: testRemoteAuthClusterID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cm.IsRemoteCluster(tt.id); got != tt.want {
				t.Fatalf("IsRemoteCluster(%q) = %v, want %v", tt.id, got, tt.want)
			}
		})
	}
	if len(provider.calls) != 0 {
		t.Fatalf("predicate resolved through the provider: %#v", provider.calls)
	}
}

func TestClassifyAuthFailure_Remote401IsBaseCredentials(t *testing.T) {
	cm, pool := remoteTestCM(t)
	unauthorized := remoteTestUnauthorized()

	got := cm.ClassifyAuthFailure(unauthorized, testRemoteAuthClusterID, AuthRequestInfo{})
	if got.Kind != AuthFailureBaseCredentials || got.Err != unauthorized {
		t.Fatalf("classification = (%v, %v), want base credentials with original error", got.Kind, got.Err)
	}
	cm.ProjectDataPathAuthFailure(testRemoteAuthClusterID, got)
	assertRemoteNotHeld(t, cm, pool, testRemoteAuthClusterID)
}

func TestClassifyAuthFailure_RemoteUnimpersonated403IsRequestLocal(t *testing.T) {
	cm, pool := remoteTestCM(t)
	forbidden := remoteTestForbidden()

	got := cm.ClassifyAuthFailure(forbidden, testRemoteAuthClusterID, AuthRequestInfo{})
	if got.Kind != AuthFailureRequestForbidden || got.Err != forbidden || IsSignInExpired(got.Err) {
		t.Fatalf("classification = (%v, %v), want request-local original Forbidden", got.Kind, got.Err)
	}
	cm.ProjectDataPathAuthFailure(testRemoteAuthClusterID, got)
	assertRemoteNotHeld(t, cm, pool, testRemoteAuthClusterID)

	// The validator path carries the same kind as a request-local marker, which
	// processValidationResult must drop without touching any cluster record.
	cm.RecordProbeResult("direct", nil)
	cm.processValidationResult(testRemoteAuthClusterID, markRequestForbiddenForValidation(got.Err), false)
	direct, err := cm.GetCluster("direct")
	if err != nil || direct.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		t.Fatalf("remote validation result leaked into direct cluster: %+v err=%v", direct, err)
	}
}

func TestClassifyAuthFailure_RemoteImpersonated403IsRequestForbidden(t *testing.T) {
	cm, pool := remoteTestCM(t)
	forbidden := remoteTestForbidden()
	info := AuthRequestInfoFromConfig(&rest.Config{Impersonate: rest.ImpersonationConfig{
		UserName: "admin@example.com", Groups: []string{"vorp-admins"},
	}})

	got := cm.ClassifyAuthFailure(forbidden, testRemoteAuthClusterID, info)
	if got.Kind != AuthFailureRequestForbidden || got.Err != forbidden {
		t.Fatalf("classification = (%v, %v), want RequestForbidden with original error", got.Kind, got.Err)
	}
	cm.ProjectDataPathAuthFailure(testRemoteAuthClusterID, got)
	assertRemoteNotHeld(t, cm, pool, testRemoteAuthClusterID)
}

func TestClassifyAuthFailure_RemoteNeverCarriesSignInSentinel(t *testing.T) {
	cm, pool := remoteTestCM(t)
	forbidden := remoteTestForbidden()

	joined := cm.ClassifyAuthFailure(errors.Join(NewSignInExpiredError(), forbidden), testRemoteAuthClusterID, AuthRequestInfo{})
	if joined.Kind != AuthFailureRequestForbidden || IsSignInExpired(joined.Err) || !apierrors.IsForbidden(joined.Err) {
		t.Fatalf("joined classification = (%v, %v), want Forbidden without sentinel", joined.Kind, joined.Err)
	}

	bare := cm.ClassifyAuthFailure(NewSignInExpiredError(), testRemoteAuthClusterID, AuthRequestInfo{})
	if bare.Kind != AuthFailureNone || IsSignInExpired(bare.Err) ||
		!strings.Contains(bare.Err.Error(), "sign-in expired") || !strings.Contains(bare.Err.Error(), testRemoteAuthClusterID) {
		t.Fatalf("bare sentinel classification = (%v, %v), want flattened non-sign-in error", bare.Kind, bare.Err)
	}
	cm.ProjectDataPathAuthFailure(testRemoteAuthClusterID, joined)
	cm.ProjectDataPathAuthFailure(testRemoteAuthClusterID, bare)
	assertRemoteNotHeld(t, cm, pool, testRemoteAuthClusterID)
}

func TestClassifyAuthFailure_RemoteIgnoresTimeoutKillMarker(t *testing.T) {
	cm := newTestCMWithArmedKill(t, testRemoteAuthClusterID)
	cm.SetRemoteRestConfigProvider(&fakeRemoteRestConfigProvider{handled: true})
	ambiguous := errors.New("stream error: tunnel closed")

	got := cm.ClassifyAuthFailure(ambiguous, testRemoteAuthClusterID, AuthRequestInfo{})
	if got.Kind != AuthFailureNone || got.Err != ambiguous {
		t.Fatalf("classification = (%v, %v), want untouched non-auth error", got.Kind, got.Err)
	}
}

func TestClassifyAuthFailure_DirectRCContextKeepsKubeconfigContract(t *testing.T) {
	const id = "remote-direct"
	provider := &fakeRemoteRestConfigProvider{handled: true}

	t.Run("interactive exec stays sign-in", func(t *testing.T) {
		cm := classificationTestCM(t, id)
		cm.SetRemoteRestConfigProvider(provider)
		writeInteractiveExecKubeconfigShared(t, id, "https://10.255.255.1:443")
		got := cm.ClassifyAuthFailure(directContractForbidden(), id, AuthRequestInfo{})
		if got.Kind != AuthFailureSignInExpired || !IsSignInExpired(got.Err) {
			t.Fatalf("classification = (%v, %v), want prior sign-in mapping", got.Kind, got.Err)
		}
	})

	t.Run("static token stays base credentials", func(t *testing.T) {
		cm := classificationTestCM(t, id)
		cm.SetRemoteRestConfigProvider(provider)
		writeTokenKubeconfigShared(t, id, "https://10.255.255.1:443")
		forbidden := directContractForbidden()
		got := cm.ClassifyAuthFailure(forbidden, id, AuthRequestInfo{})
		if got.Kind != AuthFailureBaseCredentials || got.Err != forbidden {
			t.Fatalf("classification = (%v, %v), want prior base-credential mapping", got.Kind, got.Err)
		}
	})

	if len(provider.calls) != 0 {
		t.Fatalf("direct context of a remote key's name consulted the remote provider: %#v", provider.calls)
	}
}

func TestClassifyAuthFailure_UnknownRCWithoutProviderStaysSignIn(t *testing.T) {
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1", BearerToken: "token"}, "direct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	pool := &authProjectionPool{}
	cm.SetDependencies(nil, pool, nil, nil)

	got := cm.ClassifyAuthFailure(directContractForbidden(), testRemoteAuthClusterID, AuthRequestInfo{})
	if got.Kind != AuthFailureSignInExpired || !IsSignInExpired(got.Err) || !apierrors.IsForbidden(got.Err) {
		t.Fatalf("classification = (%v, %v), want prior sign-in mapping without a provider", got.Kind, got.Err)
	}
	cm.ProjectDataPathAuthFailure(testRemoteAuthClusterID, got)
	if pool.suspendCalls != 1 {
		t.Fatalf("provider-less unknown cluster lost its prior soft-hold projection: suspends=%d", pool.suspendCalls)
	}
}

// auth_failure_test.go covers request identity snapshots, authentication failure
// classification, and the resulting global projection boundaries.
package kubernetes

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestAuthRequestInfoFromConfig_CompleteImpersonationPredicate(t *testing.T) {
	tests := []struct {
		name string
		cfg  *rest.Config
		want bool
	}{
		{name: "nil config", cfg: nil},
		{name: "empty config", cfg: &rest.Config{}},
		{name: "username", cfg: &rest.Config{Impersonate: rest.ImpersonationConfig{UserName: "alice"}}, want: true},
		{name: "uid only", cfg: &rest.Config{Impersonate: rest.ImpersonationConfig{UID: "uid-1"}}, want: true},
		{name: "groups only", cfg: &rest.Config{Impersonate: rest.ImpersonationConfig{Groups: []string{"team"}}}, want: true},
		{name: "extra only", cfg: &rest.Config{Impersonate: rest.ImpersonationConfig{Extra: map[string][]string{"scope": {"read"}}}}, want: true},
		{name: "empty collections", cfg: &rest.Config{Impersonate: rest.ImpersonationConfig{Groups: []string{}, Extra: map[string][]string{}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AuthRequestInfoFromConfig(tt.cfg).IsImpersonated(); got != tt.want {
				t.Fatalf("IsImpersonated() = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("snapshot stays immutable after config mutation", func(t *testing.T) {
		cfg := &rest.Config{Impersonate: rest.ImpersonationConfig{UserName: "alice"}}
		impersonated := AuthRequestInfoFromConfig(cfg)
		cfg.Impersonate = rest.ImpersonationConfig{}
		if !impersonated.IsImpersonated() {
			t.Fatal("clearing the source config mutated the captured request identity")
		}

		baseCfg := &rest.Config{}
		base := AuthRequestInfoFromConfig(baseCfg)
		baseCfg.Impersonate.Groups = []string{"later"}
		if base.IsImpersonated() {
			t.Fatal("later config mutation changed a base request snapshot")
		}
	})
}

func TestClassifyAuthFailure_RequestAwareMatrix(t *testing.T) {
	const id = "auth-matrix"
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p1", errors.New("denied"))
	unauthorized := apierrors.NewUnauthorized("backend token rejected")

	staticWriters := []struct {
		name  string
		write func(*testing.T, string, string) string
	}{
		{name: "bearer", write: writeTokenKubeconfigShared},
		{name: "client certificate", write: writeClientCertKubeconfigShared},
	}
	for _, writer := range staticWriters {
		for _, authErr := range []struct {
			name string
			err  error
		}{{name: "401", err: unauthorized}, {name: "403", err: forbidden}} {
			t.Run("static "+writer.name+" "+authErr.name, func(t *testing.T) {
				cm := classificationTestCM(t, id)
				writer.write(t, id, "https://10.255.255.1:443")
				got := cm.ClassifyAuthFailure(authErr.err, id, AuthRequestInfo{})
				if got.Kind != AuthFailureBaseCredentials || got.Err != authErr.err {
					t.Fatalf("classification = (%v, %v), want base credentials with original error", got.Kind, got.Err)
				}
			})
		}
	}

	t.Run("actual impersonated bare 403 is request local", func(t *testing.T) {
		cm := classificationTestCM(t, id)
		writeTokenKubeconfigShared(t, id, "https://10.255.255.1:443")
		info := AuthRequestInfoFromConfig(&rest.Config{Impersonate: rest.ImpersonationConfig{Groups: []string{"viewer"}}})
		got := cm.ClassifyAuthFailure(forbidden, id, info)
		if got.Kind != AuthFailureRequestForbidden || got.Err != error(forbidden) {
			t.Fatalf("classification = (%v, %v), want request-local original Forbidden", got.Kind, got.Err)
		}
	})

	t.Run("actual impersonated 401 remains backend auth", func(t *testing.T) {
		cm := classificationTestCM(t, id)
		writeTokenKubeconfigShared(t, id, "https://10.255.255.1:443")
		info := AuthRequestInfoFromConfig(&rest.Config{Impersonate: rest.ImpersonationConfig{UserName: "alice"}})
		got := cm.ClassifyAuthFailure(unauthorized, id, info)
		if got.Kind != AuthFailureBaseCredentials || got.Err != error(unauthorized) {
			t.Fatalf("classification = (%v, %v), want backend base-credential failure", got.Kind, got.Err)
		}
	})

	t.Run("explicit sentinel wins over joined impersonated 403", func(t *testing.T) {
		cm := classificationTestCM(t, id)
		writeTokenKubeconfigShared(t, id, "https://10.255.255.1:443")
		joined := errors.Join(NewSignInExpiredError(), forbidden)
		info := AuthRequestInfoFromConfig(&rest.Config{Impersonate: rest.ImpersonationConfig{UID: "uid-1"}})
		got := cm.ClassifyAuthFailure(joined, id, info)
		if got.Kind != AuthFailureSignInExpired || !IsSignInExpired(got.Err) || !apierrors.IsForbidden(got.Err) {
			t.Fatalf("joined classification lost sentinel or Forbidden: kind=%v err=%v", got.Kind, got.Err)
		}
	})

	appDriven := []struct {
		name  string
		write func(*testing.T, string, string) string
	}{
		{name: "interactive exec", write: writeInteractiveExecKubeconfigShared},
		{name: "unknown exec", write: writeUnknownExecKubeconfigShared},
		{name: "silent exec", write: writeSilentExecKubeconfigShared},
		{name: "legacy auth provider", write: writeOIDCAuthProviderKubeconfigShared},
	}
	for _, source := range appDriven {
		t.Run(source.name+" preserves sign-in mapping", func(t *testing.T) {
			cm := classificationTestCM(t, id)
			source.write(t, id, "https://10.255.255.1:443")
			got := cm.ClassifyAuthFailure(forbidden, id, AuthRequestInfo{})
			if got.Kind != AuthFailureSignInExpired || !IsSignInExpired(got.Err) || !apierrors.IsForbidden(got.Err) {
				t.Fatalf("classification = (%v, %v), want sign-in with preserved Forbidden", got.Kind, got.Err)
			}
		})
	}

	t.Run("unresolved profile preserves prior sign-in classification", func(t *testing.T) {
		cm := classificationTestCM(t, id)
		t.Setenv("KUBECONFIG", t.TempDir()+"/missing")
		got := cm.ClassifyAuthFailure(unauthorized, id, AuthRequestInfo{})
		if got.Kind != AuthFailureSignInExpired || !IsSignInExpired(got.Err) {
			t.Fatalf("classification = (%v, %v), want conservative sign-in on unresolved profile", got.Kind, got.Err)
		}
	})
}

func TestClassifyAuthFailure_ImpersonatedForbiddenDrainsTimeoutMarker(t *testing.T) {
	const id = "marker"
	cm := newTestCMWithArmedKill(t, id)
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "s1", errors.New("denied"))
	info := AuthRequestInfoFromConfig(&rest.Config{Impersonate: rest.ImpersonationConfig{Extra: map[string][]string{"scope": {"read"}}}})

	got := cm.ClassifyAuthFailure(forbidden, id, info)
	if got.Kind != AuthFailureRequestForbidden || IsSignInExpired(got.Err) {
		t.Fatalf("classification = (%v, %v), want request-local Forbidden", got.Kind, got.Err)
	}
	if later := cm.ClassifyAuthFailure(errors.New("later ambiguous error"), id, AuthRequestInfo{}); later.Kind != AuthFailureNone {
		t.Fatalf("timeout marker survived request-local 403: later=%v", later)
	}
}

type authProjectionPool struct{ suspendCalls int }

func (*authProjectionPool) InvalidateCluster(string) error { return nil }
func (*authProjectionPool) ResumeCluster(string)           {}
func (*authProjectionPool) IsSuspended(string) bool        { return false }
func (p *authProjectionPool) SuspendCluster(string) error {
	p.suspendCalls++
	return nil
}

func TestProjectDataPathAuthFailure_BaseCredentialsPreservesCauseAndRecovery(t *testing.T) {
	const id = "base-projection"
	cm, err := NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1", BearerToken: "token"}, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	pool := &authProjectionPool{}
	cm.SetDependencies(nil, pool, nil, nil)
	cm.RecordProbeResult(id, nil)

	unauthorized := apierrors.NewUnauthorized("backend token rejected")
	result := cm.ClassifyAuthFailure(unauthorized, id, AuthRequestInfo{})
	cm.ProjectDataPathAuthFailure(id, result)

	cluster, err := cm.GetCluster(id)
	if err != nil {
		t.Fatal(err)
	}
	if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
		cluster.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED ||
		cluster.ErrorMessage != unauthorized.Error() {
		t.Fatalf("base projection = status %v reason %v message %q", cluster.Status, cluster.Reason, cluster.ErrorMessage)
	}
	if pool.suspendCalls != 0 || cm.IsBackgroundPaused(id) {
		t.Fatalf("base rejection must remain retryable: suspends=%d paused=%v", pool.suspendCalls, cm.IsBackgroundPaused(id))
	}

	cm.RecordProbeResult(id, nil)
	recovered, _ := cm.GetCluster(id)
	if recovered.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY || recovered.ErrorMessage != "" {
		t.Fatalf("ordinary recovery did not clear base failure: %+v", recovered)
	}
}

func TestProjectDataPathAuthFailure_ExplicitSentinelStillSoftHolds(t *testing.T) {
	const id = "explicit-projection"
	cm := classificationTestCM(t, id)
	writeInteractiveExecKubeconfigShared(t, id, "https://10.255.255.1:443")
	pool := &authProjectionPool{}
	cm.SetDependencies(nil, pool, nil, nil)
	cm.RecordProbeResult(id, nil)

	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p1", errors.New("denied"))
	combined := errors.Join(NewSignInExpiredError(), forbidden)
	info := AuthRequestInfoFromConfig(&rest.Config{Impersonate: rest.ImpersonationConfig{UserName: "viewer"}})
	result := cm.ClassifyAuthFailure(combined, id, info)
	cm.ProjectDataPathAuthFailure(id, result)

	cluster, _ := cm.GetCluster(id)
	if result.Kind != AuthFailureSignInExpired || !apierrors.IsForbidden(result.Err) ||
		pool.suspendCalls != 1 || !cm.IsBackgroundPaused(id) ||
		cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
		cluster.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH {
		t.Fatalf("explicit sign-in projection lost priority/cause: result=%+v cluster=%+v suspends=%d paused=%v",
			result, cluster, pool.suspendCalls, cm.IsBackgroundPaused(id))
	}
}

func TestProcessValidationResult_RequestMarkerCannotHideExplicitSignIn(t *testing.T) {
	const id = "marker-priority"
	cm := classificationTestCM(t, id)
	writeInteractiveExecKubeconfigShared(t, id, "https://10.255.255.1:443")
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p1", errors.New("denied"))
	marked := markRequestForbiddenForValidation(errors.Join(NewSignInExpiredError(), forbidden))

	cm.processValidationResult(id, marked, false)
	cluster, _ := cm.GetCluster(id)
	if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
		cluster.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH {
		t.Fatalf("request marker hid explicit sign-in identity: %+v", cluster)
	}
}

func TestValidateClusterHealth_ImpersonatedForbiddenDoesNotProject(t *testing.T) {
	const id = "validator-local"
	forbidden := &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure, Reason: metav1.StatusReasonForbidden,
		Code: http.StatusForbidden, Message: "versions is forbidden for impersonated user",
	}
	rt := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"kind":"Status","apiVersion":"v1","status":"%s","message":%q,"reason":"%s","code":%d}`,
			forbidden.Status, forbidden.Message, forbidden.Reason, forbidden.Code)
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
	cm, err := NewClusterManagerWithConfig(&rest.Config{
		Host: "https://localhost:6443", Transport: rt,
		Impersonate: rest.ImpersonationConfig{UserName: "viewer@example.com"},
	}, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	pool := &authProjectionPool{}
	cm.SetDependencies(nil, pool, nil, nil)
	cm.RecordProbeResult(id, nil)

	validationErr := cm.ValidateClusterHealth(t.Context(), id)
	if validationErr == nil || !apierrors.IsForbidden(validationErr) {
		t.Fatalf("ValidateClusterHealth error = %v, want typed Forbidden", validationErr)
	}
	cm.RecordProbeResult(id, validationErr)
	cluster, _ := cm.GetCluster(id)
	if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY || pool.suspendCalls != 0 || cm.IsBackgroundPaused(id) {
		t.Fatalf("request-local validator error changed global state: cluster=%+v suspends=%d paused=%v", cluster, pool.suspendCalls, cm.IsBackgroundPaused(id))
	}
}

func TestValidateClusterHealth_BaseUnauthorizedProjectsCauseAndRecovers(t *testing.T) {
	const id = "validator-base"
	rt := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		body := `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"backend bearer token rejected","reason":"Unauthorized","code":401}`
		return &http.Response{
			StatusCode: http.StatusUnauthorized,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})
	cm, err := NewClusterManagerWithConfig(&rest.Config{
		Host: "https://localhost:6443", Transport: rt, BearerToken: "base-token",
	}, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	pool := &authProjectionPool{}
	cm.SetDependencies(nil, pool, nil, nil)
	cm.RecordProbeResult(id, nil)

	validationErr := cm.ValidateClusterHealth(t.Context(), id)
	if validationErr == nil || !apierrors.IsUnauthorized(validationErr) || IsSignInExpired(validationErr) {
		t.Fatalf("ValidateClusterHealth error = %v, want original backend Unauthorized", validationErr)
	}
	cm.RecordProbeResult(id, validationErr)
	cluster, _ := cm.GetCluster(id)
	if cluster.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
		cluster.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED ||
		cluster.ErrorMessage != validationErr.Error() ||
		pool.suspendCalls != 0 || cm.IsBackgroundPaused(id) {
		t.Fatalf("base validator projection = cluster=%+v suspends=%d paused=%v",
			cluster, pool.suspendCalls, cm.IsBackgroundPaused(id))
	}

	cm.RecordProbeResult(id, nil)
	recovered, _ := cm.GetCluster(id)
	if recovered.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY || recovered.ErrorMessage != "" {
		t.Fatalf("validator recovery did not clear cause: %+v", recovered)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func classificationTestCM(t *testing.T, id string) *ClusterManager {
	t.Helper()
	return createTestClusterManager(t, map[string]*Cluster{
		id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	})
}

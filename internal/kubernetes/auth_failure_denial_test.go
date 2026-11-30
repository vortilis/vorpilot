// auth_failure_denial_test.go covers this: an apiserver authorization denial
// that names an authenticated user is request-local on every kubeconfig cluster —
// the credentials were accepted, only RBAC refused — while anonymous and
// nameless 403s and every 401 keep the credential contract.
package kubernetes

import (
	"errors"
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// authorizerDenial builds the 403 the apiserver authorizer returns: the
// resource-scoped NewForbidden wrapping forbiddenMessage's text.
func authorizerDenial(resource, user, tail string) error {
	return apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "",
		fmt.Errorf("User %q cannot %s", user, tail))
}

func TestAuthorizationDenialUser(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantUser string
		wantOK   bool
	}{
		{
			name:     "cluster scope list",
			err:      authorizerDenial("pods", "system:serviceaccount:team-a:limited", `list resource "pods" in API group "" at the cluster scope`),
			wantUser: "system:serviceaccount:team-a:limited", wantOK: true,
		},
		{
			name:     "namespaced watch",
			err:      authorizerDenial("secrets", "dev@vortilis.com", `watch resource "secrets" in API group "" in the namespace "team-b"`),
			wantUser: "dev@vortilis.com", wantOK: true,
		},
		{
			name: "non-resource path",
			err: apierrors.NewForbidden(schema.GroupResource{}, "",
				errors.New(`User "alice" cannot get path "/metrics"`)),
			wantUser: "alice", wantOK: true,
		},
		{
			name:     "quoted name with an escaped quote",
			err:      authorizerDenial("pods", `we"ird`, `list resource "pods" in API group "" at the cluster scope`),
			wantUser: `we"ird`, wantOK: true,
		},
		{
			name:     "anonymous is still parsed",
			err:      authorizerDenial("namespaces", "system:anonymous", `list resource "namespaces" in API group "" at the cluster scope`),
			wantUser: "system:anonymous", wantOK: true,
		},
		{
			name: "admission refusal names no user",
			err: apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "web",
				errors.New(`exceeded quota: compute, requested: pods=1, used: pods=10, limited: pods=10`)),
		},
		{
			name: "bare denied text",
			err:  apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p1", errors.New("denied")),
		},
		{
			name: "wrapped denial still found",
			err: fmt.Errorf("list failed: %w",
				authorizerDenial("pods", "bob", `list resource "pods" in API group "" at the cluster scope`)),
			wantUser: "bob", wantOK: true,
		},
		{
			name: "401 is not a denial",
			err:  apierrors.NewUnauthorized(`User "bob" cannot list`),
		},
		{
			name: "plain error",
			err:  errors.New(`forbidden: User "bob" cannot list`),
		},
		{
			name: "reason not Forbidden",
			err: &apierrors.StatusError{ErrStatus: metav1.Status{
				Reason: metav1.StatusReasonBadRequest, Message: `forbidden: User "bob" cannot list`,
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user, ok := authorizationDenialUser(tt.err)
			if ok != tt.wantOK || user != tt.wantUser {
				t.Fatalf("authorizationDenialUser = (%q, %v), want (%q, %v)", user, ok, tt.wantUser, tt.wantOK)
			}
		})
	}
}

func TestIsAuthenticatedDenial(t *testing.T) {
	tail := `list resource "pods" in API group "" at the cluster scope`
	if !isAuthenticatedDenial(authorizerDenial("pods", "alice", tail)) {
		t.Fatal("named user denial must count as authenticated")
	}
	if isAuthenticatedDenial(authorizerDenial("pods", "system:anonymous", tail)) {
		t.Fatal("anonymous denial must not count as authenticated")
	}
	if isAuthenticatedDenial(authorizerDenial("pods", "", tail)) {
		t.Fatal("nameless denial must not count as authenticated")
	}
}

// Every kubeconfig credential class: a named-user denial is request-local and
// leaves no sign-in sentinel; anonymous and nameless 403s and 401 keep the credential contract.
func TestClassifyAuthFailure_AuthenticatedDenialIsRequestLocal(t *testing.T) {
	const id = "denial-matrix"
	tail := `list resource "pods" in API group "" at the cluster scope`
	named := authorizerDenial("pods", "system:serviceaccount:team-a:limited", tail)
	anonymous := authorizerDenial("pods", "system:anonymous", tail)
	nameless := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "p1", errors.New("denied"))
	unauthorized := apierrors.NewUnauthorized("token rejected")

	sources := []struct {
		name   string
		write  func(*testing.T, string, string) string
		static bool
	}{
		{name: "bearer", write: writeTokenKubeconfigShared, static: true},
		{name: "client certificate", write: writeClientCertKubeconfigShared, static: true},
		{name: "interactive exec", write: writeInteractiveExecKubeconfigShared},
		{name: "unknown exec", write: writeUnknownExecKubeconfigShared},
		{name: "silent exec", write: writeSilentExecKubeconfigShared},
		{name: "legacy auth provider", write: writeOIDCAuthProviderKubeconfigShared},
	}
	for _, source := range sources {
		t.Run(source.name+" named denial", func(t *testing.T) {
			cm := classificationTestCM(t, id)
			source.write(t, id, "https://10.255.255.1:443")
			got := cm.ClassifyAuthFailure(named, id, AuthRequestInfo{})
			if got.Kind != AuthFailureRequestForbidden || IsSignInExpired(got.Err) || got.Err != named {
				t.Fatalf("classification = (%v, %v), want request-local original denial", got.Kind, got.Err)
			}
		})
		for _, keep := range []struct {
			name string
			err  error
		}{{"anonymous 403", anonymous}, {"nameless 403", nameless}, {"401", unauthorized}} {
			t.Run(source.name+" "+keep.name+" keeps the credential contract", func(t *testing.T) {
				cm := classificationTestCM(t, id)
				source.write(t, id, "https://10.255.255.1:443")
				got := cm.ClassifyAuthFailure(keep.err, id, AuthRequestInfo{})
				want := AuthFailureSignInExpired
				if source.static {
					want = AuthFailureBaseCredentials
				}
				if got.Kind != want {
					t.Fatalf("classification kind = %v, want %v", got.Kind, want)
				}
			})
		}
	}

	t.Run("explicit sign-in sentinel still wins over a named denial", func(t *testing.T) {
		cm := classificationTestCM(t, id)
		writeInteractiveExecKubeconfigShared(t, id, "https://10.255.255.1:443")
		got := cm.ClassifyAuthFailure(errors.Join(NewSignInExpiredError(), named), id, AuthRequestInfo{})
		if got.Kind != AuthFailureSignInExpired {
			t.Fatalf("classification kind = %v, want sign-in expired", got.Kind)
		}
	})
}

// A named denial drains the exec timeout-kill marker like an impersonated 403,
// so the marker cannot relabel a later unrelated error.
func TestClassifyAuthFailure_AuthenticatedDenialDrainsTimeoutMarker(t *testing.T) {
	const id = "denial-marker"
	cm := newTestCMWithArmedKill(t, id)
	denial := authorizerDenial("pods", "alice", `list resource "pods" in API group "" at the cluster scope`)
	if got := cm.ClassifyAuthFailure(denial, id, AuthRequestInfo{}); got.Kind != AuthFailureRequestForbidden {
		t.Fatalf("classification kind = %v, want request-local", got.Kind)
	}
	if later := cm.ClassifyAuthFailure(errors.New("later ambiguous error"), id, AuthRequestInfo{}); later.Kind != AuthFailureNone {
		t.Fatalf("timeout marker survived a named denial: later=%v", later)
	}
}

// The data path leaves global health alone for a named denial: no probe result,
// no soft-hold — the cluster stays as it was.
func TestProjectDataPathAuthFailure_AuthenticatedDenialIsNoOp(t *testing.T) {
	const id = "denial-projection"
	cm := classificationTestCM(t, id)
	writeTokenKubeconfigShared(t, id, "https://10.255.255.1:443")
	pool := &authProjectionPool{}
	cm.informerPool = pool
	denial := authorizerDenial("pods", "alice", `list resource "pods" in API group "" at the cluster scope`)

	cm.ProjectDataPathAuthFailure(id, cm.ClassifyAuthFailure(denial, id, AuthRequestInfo{}))

	if pool.suspendCalls != 0 {
		t.Fatalf("SuspendCluster called %d times for a request-local denial", pool.suspendCalls)
	}
	cm.clustersMutex.RLock()
	cluster := cm.clusters[id]
	cm.clustersMutex.RUnlock()
	if cluster != nil && cluster.ErrorMessage != "" {
		t.Fatalf("cluster health recorded %q for a request-local denial", cluster.ErrorMessage)
	}
}

// map_auth_failure_test.go — unit coverage for ClusterManager.MapAuthFailure, the
// single source of the (a)∨(b)∨(c) background-auth-failure policy
// shared by ValidateClusterHealth and the informer relist path.
package kubernetes

import (
	"errors"
	"fmt"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	"vortilis.com/vorpilot/internal/kubernetes/execfork"
)

// newTestCMWithArmedKill builds a ClusterManager whose execAuthEngine is a REAL
// *execauth.Engine with the one-shot timeout-kill marker ARMED for clusterID — so
// MapAuthFailure clause (c) AND the connectivity short-circuit
// / drain run against the genuine consume-on-read marker (LastKillWasTimeout
// deletes-on-read), NOT an always-true stub. The engine takes a nil parent ctx +
// nil log (noopLogger fallback, NewEngine guard) — no subprocess, no logger noise.
func newTestCMWithArmedKill(t *testing.T, clusterID string) *ClusterManager {
	t.Helper()
	cm := newTestCM(t)
	eng := execauth.NewEngine(nil, 30*time.Second, 5*time.Second, time.Second, nil)
	t.Cleanup(eng.Shutdown)
	eng.ArmTimeoutKillForTest(clusterID)
	cm.execAuthEngine = eng
	return cm
}

// TestMapAuthFailure pins the policy: an exec-auth sign-in expiry — (a) the gate
// sentinel / ErrAcquireDisallowed, or (b) a kube-API 401/403 — converges onto the
// errSignInExpired sentinel, while every other error is returned untouched. The
// engine-dependent (c) timeout-kill is covered by the execauth LastKillWasTimeout
// tests + the ValidateClusterHealth path; here execAuthEngine is nil (newTestCM)
// so (c) never fires and only (a)/(b) are exercised.
func TestMapAuthFailure(t *testing.T) {
	cm := newTestCM(t) // execAuthEngine == nil

	generic := errors.New("connection refused")

	cases := []struct {
		name        string
		err         error
		wantSignIn  bool // expect IsSignInExpired(result)
		wantSameErr bool // expect result == input err (untouched)
	}{
		{"nil error → nil", nil, false, true},
		{"gate sentinel (NewSignInExpiredError)", NewSignInExpiredError(), true, false},
		{"raw ErrAcquireDisallowed (wrapped)", fmt.Errorf("getting credentials: %w", execfork.ErrAcquireDisallowed), true, false},
		{"kube-API 401", apierrors.NewUnauthorized("token expired"), true, false},
		{"kube-API 403", apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "x", errors.New("denied")), true, false},
		{"generic error → untouched", generic, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cm.MapAuthFailure(tc.err, "cluster-x")
			if IsSignInExpired(got) != tc.wantSignIn {
				t.Fatalf("IsSignInExpired(MapAuthFailure(%v)) = %v, want %v", tc.err, IsSignInExpired(got), tc.wantSignIn)
			}
			if tc.wantSameErr && got != tc.err {
				t.Fatalf("non-auth/nil error must be returned untouched: got %v, want %v", got, tc.err)
			}
		})
	}
}

// TestMapAuthFailure_ConnectivityErrorIsNotSignInExpired pins the
// connectivity-wins rule: a clear data-plane net-connectivity error
// is NOT classified as sign-in-expiry — EVEN when the engine timeout-kill marker
// (clause c) is ARMED. The genuine paths still hold: errSignInExpired / 401 / 403
// → sign-in-expiry for ANY class; and a bare deadline-kill with NO connectivity
// wording (armed marker, clause c) → still sign-in-expiry (clause c preserved).
func TestMapAuthFailure_ConnectivityErrorIsNotSignInExpired(t *testing.T) {
	// A connectivity err WITH an armed timeout-kill marker → NOT
	// sign-in-expiry: connectivity wins, short-circuiting clause (c). Cover both
	// detection paths — the string predicate AND net.Error.Timeout().
	connCases := []struct {
		name string
		err  error
	}{
		{"dial_tcp_io_timeout", errors.New(`Get "https://10.0.0.1:443/version?timeout=5s": dial tcp 10.0.0.1:443: i/o timeout`)},
		{"connection_refused", errors.New(`dial tcp 10.0.0.1:443: connect: connection refused`)},
		{"no_route_to_host", errors.New(`dial tcp 10.0.0.1:443: connect: no route to host`)},
		{"net_error_timeout", &timeoutNetErr{}}, // net.Error with Timeout()==true (no connectivity wording)
	}
	for _, tc := range connCases {
		t.Run(tc.name, func(t *testing.T) {
			cm := newTestCMWithArmedKill(t, "c") // clause (c) marker ARMED
			if IsSignInExpired(cm.MapAuthFailure(tc.err, "c")) {
				t.Fatalf("connectivity err %q with an armed timeout-kill must NOT map to sign-in-expiry (FORK-1 Option X: connectivity wins over clause c)", tc.name)
			}
		})
	}

	// (genuine paths preserved — do-not-break) a real sign-in-expiry signal is still
	// sign-in-expiry even with the connectivity wording absent and regardless of class.
	genuineCases := []struct {
		name string
		err  error
	}{
		{"gate_sentinel", NewSignInExpiredError()},
		{"acquire_disallowed_wrapped", fmt.Errorf("getting credentials: %w", execfork.ErrAcquireDisallowed)},
		{"kube_api_401", apierrors.NewUnauthorized("token expired")},
		{"kube_api_403", apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "x", errors.New("denied"))},
	}
	for _, tc := range genuineCases {
		t.Run("genuine_"+tc.name, func(t *testing.T) {
			cm := newTestCMWithArmedKill(t, "c")
			if !IsSignInExpired(cm.MapAuthFailure(tc.err, "c")) {
				t.Fatalf("genuine auth signal %q must still map to sign-in-expiry (do-not-break)", tc.name)
			}
		})
	}

	// (clause c preserved) a bare deadline-kill with NO connectivity wording (armed
	// marker) → still sign-in-expiry: connectivity did NOT win, so clause (c) fires.
	t.Run("bare_timeout_kill_no_connectivity_still_signin", func(t *testing.T) {
		cm := newTestCMWithArmedKill(t, "c")
		bareErr := errors.New("context deadline exceeded")
		if !IsSignInExpired(cm.MapAuthFailure(bareErr, "c")) {
			t.Fatalf("an armed timeout-kill with no connectivity wording must still map to sign-in-expiry (clause c preserved)")
		}
	})
}

// TestMapAuthFailure_ConnectivityShortCircuitDrainsTimeoutKillMarker pins that
// the connectivity short-circuit DRAINS the one-shot consume-on-read
// timeout-kill marker, so a FOLLOW-UP non-connectivity call on the SAME cluster does
// NOT see a stale armed marker → no delayed false sign-in-expiry. Uses the REAL
// engine marker (consume-on-read), so the drain is genuinely observable — an
// always-true stub would mask the bug.
func TestMapAuthFailure_ConnectivityShortCircuitDrainsTimeoutKillMarker(t *testing.T) {
	cm := newTestCMWithArmedKill(t, "c") // marker ARMED for "c"

	// Tick 1: connectivity err short-circuits (Option X) AND drains the marker.
	connErr := errors.New(`dial tcp 10.0.0.1:443: i/o timeout`)
	if IsSignInExpired(cm.MapAuthFailure(connErr, "c")) {
		t.Fatalf("connectivity err must short-circuit to NOT sign-in-expiry (Option X)")
	}

	// Tick 2: a LATER NON-connectivity error on the SAME cluster must NOT see the
	// now-drained marker — clause (c) reads false → no false-flip. Without the
	// drain, the stale armed marker would map this to sign-in-expired.
	laterErr := errors.New("some unrelated transient error")
	if IsSignInExpired(cm.MapAuthFailure(laterErr, "c")) {
		t.Fatalf("a follow-up non-connectivity tick must NOT false-flip: the connectivity short-circuit must have drained the one-shot timeout-kill marker")
	}
}

// timeoutNetErr is a minimal net.Error whose Timeout() is true and whose message
// carries NO connectivity substring — so it exercises the net.Error.Timeout()
// detection branch of isConnectivityError independently of the string predicate.
type timeoutNetErr struct{}

func (*timeoutNetErr) Error() string   { return "operation timed out" }
func (*timeoutNetErr) Timeout() bool   { return true }
func (*timeoutNetErr) Temporary() bool { return true }

// TestMapAuthFailure_NilReceiver: a nil *ClusterManager must not panic and must
// return the error unchanged (passthrough — the same nil-safety contract as the
// rest of the exec-auth surface, e.g. execRequiresInteractiveAcquire).
func TestMapAuthFailure_NilReceiver(t *testing.T) {
	var cm *ClusterManager
	in := apierrors.NewUnauthorized("nope")
	if got := cm.MapAuthFailure(in, "c"); got != error(in) {
		t.Fatalf("nil receiver must return err unchanged, got %v", got)
	}
}

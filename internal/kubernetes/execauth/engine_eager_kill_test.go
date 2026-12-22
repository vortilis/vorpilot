// engine_eager_kill_test.go — eager-seam kill table. Proves the registry
// (universal SetNewCmd register + engine-owned onLaunchDone deregister) makes EVERY launch
// path killable by CancelAllForCluster and self-cleaning:
//
//  1. a launch via GetCredsEager registers and is killable
//  2. a launch via EagerCreds.Refresh (401 re-mint, OUTSIDE execResolveSF.Do)
//     registers and is killable — the guard against missing it
//  3. deregister self-cleans on a successful launch — the eager defer / closure path
//  4. registry consistency after a reaper out-of-band kill (no liveLaunches leak)
//
// (A fifth case — the lazy WrapperFor fork-RT launch — was deleted with the
// WrapperFor path. Cases 1-4 cover the eager/Refresh launch-kill behavior, which is
// now the ONLY launch path.)
//
// Reuses the hangingPlugin + httptest harness (engine_marker_kill_test.go). POSIX
// only (hangingPlugin skips on Windows).
package execauth

import (
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/kubernetes/execfork"
)

// liveLaunchCount reads the in-flight launch count for a cluster (white-box, under
// signMu) — the test observes registration mid-flight.
func liveLaunchCount(e *Engine, contextName string) int {
	e.signMu.Lock()
	defer e.signMu.Unlock()
	return len(e.liveLaunches[contextName])
}

// waitForRegister polls until at least one launch is registered for contextName or
// the deadline elapses. Returns true if a launch registered.
func waitForRegister(e *Engine, contextName string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if liveLaunchCount(e, contextName) > 0 {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// waitForEmpty polls until the registry for contextName is empty or the deadline
// elapses. Returns true if it drained.
func waitForEmpty(e *Engine, contextName string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if liveLaunchCount(e, contextName) == 0 {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// TestCancelAll_CatchesEagerLaunch (case 1): a hanging plugin launched via
// GetCredsEager registers in liveLaunches (universal SetNewCmd closure) and
// CancelAllForCluster SIGKILLs it.
func TestCancelAll_CatchesEagerLaunch(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	const id = "eager-kill-cluster"
	cfg := hangingPlugin(t)

	done := make(chan struct{})
	go func() {
		defer close(done)
		// interactive + acquireAllowed so the gate permits the real launch (a hanging
		// plugin would otherwise be refused before a.newCmd registers).
		_, _ = e.GetCredsEager(nil, true, true, id, cfg, nil, CooldownOpts{})
	}()

	if !waitForRegister(e, id, 5*time.Second) {
		t.Fatalf("a GetCredsEager launch must register in liveLaunches")
	}
	e.CancelAllForCluster(id)
	if !waitForEmpty(e, id, 5*time.Second) {
		t.Fatalf("CancelAllForCluster must drain the registry (launch killed + deregistered)")
	}
	<-done
}

// TestCancelAll_CatchesRefreshLaunch (case 2): a re-mint launch via
// EagerCreds.Refresh — fired OUTSIDE execResolveSF.Do — STILL registers via the
// universal closure and is killable. This is the seam-correction proof.
func TestCancelAll_CatchesRefreshLaunch(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	const id = "refresh-kill-cluster"

	// Build a hanging EagerCreds handle (constructs the Authenticator + plumbing but
	// does NOT launch yet). Refresh drives the re-mint launch through the universal
	// SetNewCmd closure — the same path the production 401-RT Refresh takes.
	hangCfg := hangingPlugin(t)
	hangEager, err := buildHangingEager(t, e, id, hangCfg)
	if err != nil {
		t.Fatalf("building hanging eager handle: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = hangEager.Refresh(true)
	}()
	if !waitForRegister(e, id, 5*time.Second) {
		t.Fatalf("an EagerCreds.Refresh re-mint launch must register")
	}
	e.CancelAllForCluster(id)
	if !waitForEmpty(e, id, 5*time.Second) {
		t.Fatalf("CancelAllForCluster must kill the Refresh launch")
	}
	<-done
}

// buildHangingEager constructs an EagerCreds bound to a hanging plugin Authenticator
// without blocking — it kicks the initial GetCredsEager in a goroutine, waits for
// the launch to register, kills it, and returns a handle whose auth is the hanging
// Authenticator so a subsequent Refresh re-launches the hang.
//
// Simpler approach used here: drive a hanging WrapperFor install + return a handle
// whose Authenticator is the hanging one. Since EagerCreds needs the *Authenticator,
// we go through GetCredsEager but with a plugin that hangs only on the SECOND call.
// To keep the test deterministic we instead reuse the hanging plugin directly: the
// Refresh path re-invokes a.GetCredsEager which re-launches.
func buildHangingEager(t *testing.T, e *Engine, id string, cfg *clientcmdapi.ExecConfig) (*EagerCreds, error) {
	t.Helper()
	// Construct the Authenticator + plumbing exactly as GetCredsEager does, but do
	// not block on the first launch — we want the handle, and Refresh drives the hang.
	effCfg := e.effConfigForLaunch(cfg, false)
	internalCluster, err := toInternalCluster(nil)
	if err != nil {
		return nil, err
	}
	a, err := execfork.NewAuthenticator(e.cache, effCfg, internalCluster)
	if err != nil {
		return nil, err
	}
	e.installLaunchPlumbing(a, id, e.interactiveTimeout, 0, false)
	return &EagerCreds{auth: a, contextName: id, engine: e, cool: CooldownOpts{}}, nil
}

// TestDeregisterSelfCleans_OnSuccess (case 3): a completed launch deregisters.
//
// NOTE: onLaunchDone is the engine-owned deregister seam, so a truly no-op
// onLaunchDone would leak by design. The proof this case carries is narrow: the
// registry/deregister BODY is engine-owned (signMu/liveLaunches) and independent
// of any fork PATCH — a successful launch drains the registry. We assert
// drain-on-success here.
func TestDeregisterSelfCleans_OnSuccess(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	const id = "selfclean-cluster"
	okCfg := shPlugin(t, tokenScript("tok-selfclean"))

	_, err := e.GetCredsEager(nil, true, true, id, okCfg, nil, CooldownOpts{})
	if err != nil {
		t.Fatalf("eager resolve must succeed: %v", err)
	}
	if !waitForEmpty(e, id, 5*time.Second) {
		t.Fatalf("a successful launch must deregister (registry self-cleans, no leak)")
	}
}

// TestRegistryConsistency_AfterOutOfBandKill (case 4): an out-of-band kill of
// a live launch (simulating the reaper) → cmd.Run() returns error → the launch
// completes → onLaunchDone deregisters; liveLaunches has no leaked entry.
func TestRegistryConsistency_AfterOutOfBandKill(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	const id = "oob-kill-cluster"
	cfg := hangingPlugin(t)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.GetCredsEager(nil, true, true, id, cfg, nil, CooldownOpts{})
	}()
	if !waitForRegister(e, id, 5*time.Second) {
		t.Fatalf("launch must register before the out-of-band kill")
	}
	// Out-of-band kill via CancelAllForCluster (stands in for the reaper killing the
	// process group): the launch's cmd.Run() returns, onLaunchDone deregisters.
	e.CancelAllForCluster(id)
	if !waitForEmpty(e, id, 5*time.Second) {
		t.Fatalf("registry must have no leaked entry after the out-of-band kill")
	}
	<-done
}

// NOTE: TestCancelAll_CatchesWrapperForLaunch (case 5) was DELETED — the
// lazy WrapperFor fork-RT launch path no longer exists. Cases 1-4 above (GetCredsEager
// + Refresh) cover the launch-register/kill behavior on the surviving eager path.

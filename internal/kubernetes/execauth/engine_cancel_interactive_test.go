// engine_cancel_interactive_test.go — unit coverage for the per-cluster
// launch-lifecycle registry (liveLaunches) + CancelAllForCluster reconnect-kill
// seam. Drives the REAL WrapperFor SetNewCmd closure through the fork's native
// transport (in-process httptest server, no real cluster) so registration,
// self-clean, and the external preemptive-kill path are exercised end-to-end:
//
//   - EVERY launch (interactive AND background reqInteractive=false) registers its
//     per-launch cancel under (contextName, launchID); CancelAllForCluster SIGKILLs
//     every in-flight launch for the cluster so the request(s) fail AND, because the
//     kill is context.Canceled (NOT DeadlineExceeded), it does NOT mark a
//     timeout-kill (a user supersede is not a sign-in-expiry). The inner map clears
//     on CancelAll and self-cleans to empty on each launch's clean completion via the
//     fork's onLaunchDone callback — promptly on the SUCCESS return, not at the dur
//     deadline (the AC#4 leak guard the v1 ctx.Done watcher failed; -race).
//   - The preemptive-kill emits an Info-level LogTypeAuth marker carrying the killed
//     count (asserted via a recording TypedLogger — no structured field).
//   - The probe ordering holds: a launch created AFTER CancelAllForCluster survives
//     (the self-kill guard).
//
// Companion to engine_marker_kill_test.go (deadline-kill marker) — this closes the
// external-cancel half of the SetNewCmd closure.
package execauth

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// waitLaunchRegistered polls until at least `want` launches for clusterID are
// registered (the closure runs inside getCreds, asynchronously to the caller).
func waitLaunchRegistered(t *testing.T, e *Engine, clusterID string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		e.signMu.Lock()
		n := len(e.liveLaunches[clusterID])
		e.signMu.Unlock()
		if n >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected >=%d launch(es) registered for %q within timeout", want, clusterID)
}

// hangingPluginWithToken builds a hanging ExecConfig whose Args carry a unique
// token so two calls produce two DISTINCT fork cacheKeys (exec.go:114) → two
// Authenticators with independent a.mu → genuine concurrency. The script still
// blocks far past any test deadline (the token is echoed before the sleep, so it
// never completes on its own; the engine SIGKILLs it).
func hangingPluginWithToken(t *testing.T, token string) *clientcmdapi.ExecConfig {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	return &clientcmdapi.ExecConfig{
		Command:         "sh",
		Args:            []string{"-c", ": " + token + "; sleep 60"},
		APIVersion:      execAPIV1,
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}
}

// recordingLogger captures TypedInfo and TypedWarnf calls so the preemptive-kill
// marker and the sign-in-episode marker can be asserted. Implements
// the whole TypedLogger surface; Error and Debug are discarded — no test asserts
// on them, and Debug carries one line per launch.
type recordingLogger struct {
	mu       sync.Mutex
	infoMsgs []string
	warnMsgs []string
}

func (r *recordingLogger) TypedInfo(_ string, msg string) {
	r.mu.Lock()
	r.infoMsgs = append(r.infoMsgs, msg)
	r.mu.Unlock()
}
func (r *recordingLogger) TypedError(string, string) {}

func (r *recordingLogger) TypedWarnf(_ string, format string, args ...interface{}) {
	r.mu.Lock()
	r.warnMsgs = append(r.warnMsgs, fmt.Sprintf(format, args...))
	r.mu.Unlock()
}
func (r *recordingLogger) TypedDebugf(string, string, ...interface{}) {}

// warnCount returns how many Warn lines were recorded. Race-safe: the engine logs
// from the SetNewCmd closure, i.e. off the test goroutine.
func (r *recordingLogger) warnCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.warnMsgs)
}

// TestEngine_CancelInteractive_KillsRegisteredLaunch starts a hanging interactive
// plugin in a goroutine, waits for its launch to register, then
// CancelAllForCluster: the in-flight request must fail (plugin SIGKILLed), NO
// timeout-kill marker is set (Canceled, not DeadlineExceeded), and the registry is
// cleared.
func TestEngine_CancelInteractive_KillsRegisteredLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	// Generous timeouts so the ONLY thing that ends the launch is CancelAllForCluster.
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown) // backstop: reap any in-flight plugin group.
	const clusterID = "cancel-interactive-cluster"

	cfg := hangingPlugin(t)

	// Launch via the eager GetCredsEager (the lazy WrapperFor→install→
	// roundtrip path was deleted). reqInteractive=true → the launch registers a
	// per-cluster cancel; the hanging plugin keeps GetCredsEager blocked until the kill.
	errCh := make(chan error, 1)
	go func() {
		_, launchErr := e.GetCredsEager(context.Background(), true, true, clusterID, cfg, nil, CooldownOpts{})
		errCh <- launchErr
	}()

	waitLaunchRegistered(t, e, clusterID, 1)
	e.CancelAllForCluster(clusterID)

	select {
	case reqErr := <-errCh:
		if reqErr == nil {
			t.Fatalf("CancelAllForCluster must fail the in-flight launch")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("CancelAllForCluster did not unblock the launch within 10s")
	}

	// External cancel = context.Canceled (NOT DeadlineExceeded) → no timeout-kill.
	if e.LastKillWasTimeout(clusterID) {
		t.Fatalf("a user supersede (CancelAllForCluster) must NOT mark a timeout-kill")
	}
	// The registry is cleared by CancelAllForCluster.
	e.signMu.Lock()
	n := len(e.liveLaunches[clusterID])
	e.signMu.Unlock()
	if n != 0 {
		t.Fatalf("CancelAllForCluster must clear the registry on read, got %d entries", n)
	}
}

// TestEngine_CancelAllForCluster_KillsAllAndEmitsMarker — drive TWO concurrent
// hanging launches for the SAME cluster via TWO DISTINCT ExecConfigs, wait for BOTH
// to register, then one CancelAllForCluster: BOTH requests fail (SIGKILLed), the
// inner map is empty (cleared), the supersede is context.Canceled (NOT a
// timeout-kill), and the Info marker carries the killed count "2". The two cfgs
// differ in an Args token → distinct fork cacheKey (exec.go:114) → TWO
// Authenticators with independent a.mu → genuinely concurrent. The v1 same-cfg-twice
// shape collapses to ONE Authenticator under single-flight a.mu (got 1, want 2) —
// that is why distinct cfgs are required. This pins the marquee anti-variant-B
// property: CancelAll kills *every* registered launch for the cluster, not just one.
func TestEngine_CancelAllForCluster_KillsAllAndEmitsMarker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	rec := &recordingLogger{}
	// Pass the recorder via a direct NewEngine call so the marker is observable.
	// Generous timeouts → ONLY CancelAll ends the launch. killGrace mirrors
	// newTestEngine's hardcoded 1*time.Second (engine_test.go:40).
	e := NewEngine(context.Background(), 30*time.Second, 30*time.Second, 1*time.Second, rec)
	t.Cleanup(e.Shutdown)
	const clusterID = "cancel-all-cluster"
	const wantKilled = 2 // two concurrent launches for the one cluster

	// TWO DISTINCT cfgs → two Authenticators for the ONE cluster. hangingPlugin
	// blocks so both stay registered; the distinct Args token differs the cacheKey.
	cfgs := []*clientcmdapi.ExecConfig{
		hangingPluginWithToken(t, "tokA"),
		hangingPluginWithToken(t, "tokB"),
	}

	// Launch each via the eager GetCredsEager (lazy WrapperFor deleted).
	// Two DISTINCT cfgs → two Authenticators (independent a.mu) → both launches run
	// concurrently and stay registered (hanging plugins) until CancelAllForCluster.
	errCh := make(chan error, wantKilled)
	for i := 0; i < wantKilled; i++ {
		cfg := cfgs[i]
		go func() {
			_, launchErr := e.GetCredsEager(context.Background(), true, true, clusterID, cfg, nil, CooldownOpts{})
			errCh <- launchErr
		}()
	}

	// BOTH launches must register (distinct authenticators → both in flight).
	waitLaunchRegistered(t, e, clusterID, wantKilled)

	e.CancelAllForCluster(clusterID)

	// BOTH in-flight requests must fail (every launch SIGKILLed).
	for i := 0; i < wantKilled; i++ {
		select {
		case reqErr := <-errCh:
			if reqErr == nil {
				t.Fatalf("CancelAllForCluster must fail every in-flight request (launch %d survived)", i)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("CancelAllForCluster did not unblock launch %d within 10s", i)
		}
	}

	// Supersede = context.Canceled (NOT DeadlineExceeded) → no timeout-kill.
	if e.LastKillWasTimeout(clusterID) {
		t.Fatalf("a user supersede (CancelAllForCluster) must NOT mark a timeout-kill")
	}
	// Inner map cleared on CancelAll.
	e.signMu.Lock()
	n := len(e.liveLaunches[clusterID])
	e.signMu.Unlock()
	if n != 0 {
		t.Fatalf("CancelAllForCluster must clear the registry, got %d entries", n)
	}
	// Marker emitted, naming the cluster AND the exact killed count (2) — not just
	// the "preemptively killed" prefix. Pins that the inlined count is real.
	rec.mu.Lock()
	defer rec.mu.Unlock()
	found := false
	for _, m := range rec.infoMsgs {
		if strings.Contains(m, "preemptively killed") &&
			strings.Contains(m, clusterID) &&
			strings.Contains(m, strconv.Itoa(wantKilled)) {
			found = true
		}
	}
	if !found {
		t.Fatalf("CancelAllForCluster must emit the Info marker carrying the killed count %d for %q; got %v",
			wantKilled, clusterID, rec.infoMsgs)
	}
}

// TestEngine_BackgroundLaunch_Registers — the inverted NoopCases: a
// reqInteractive=false launch now REGISTERS (the old gate is dropped). Drive a
// hanging background plugin and assert it appeared in the registry while live.
func TestEngine_BackgroundLaunch_Registers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	const clusterID = "background-registers-cluster"

	cfg := hangingPlugin(t) // hangs → stays registered until we observe it
	// reqInteractive=FALSE background launch via the eager GetCredsEager
	// (lazy WrapperFor deleted). The hanging plugin keeps it registered until kill.
	go func() {
		_, _ = e.GetCredsEager(context.Background(), false, true, clusterID, cfg, nil, CooldownOpts{})
	}()
	waitLaunchRegistered(t, e, clusterID, 1) // MUST register — the inverted invariant.
	e.CancelAllForCluster(clusterID)         // clean up the hanging launch
}

// TestEngine_Registry_SelfCleansOnCompletion — run under -race. Drive several
// fast-SUCCEEDING launches to completion; the fork's onLaunchDone callback must
// deregister each PROMPTLY on the clean cmd.Run() return (NOT at the dur deadline,
// NOT only on c.Cancel). Assert len==0 within a short poll (well under dur). This is
// the exact AC#4 regression the v1 ctx.Done watcher missed.
func TestEngine_Registry_SelfCleansOnCompletion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	const clusterID = "self-clean-cluster"
	silent := &clientcmdapi.ExecConfig{
		Command:         "sh",
		Args:            []string{"-c", tokenScript("tok-selfclean")},
		APIVersion:      execAPIV1,
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}
	for i := 0; i < 5; i++ {
		if err := driveOnce(t, e, clusterID, false, silent); err != nil {
			t.Fatalf("silent launch %d must succeed, got %v", i, err)
		}
	}
	// onLaunchDone fires the deferred deregister as refreshCredsLocked returns; poll
	// to settle the brief async window. MUST reach 0 well before dur=30s.
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.signMu.Lock()
		n := len(e.liveLaunches[clusterID])
		e.signMu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("registry must self-clean to 0 PROMPTLY after a SUCCESS return (onLaunchDone), got %d", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestEngine_ForgetCluster_CancelsLiveLaunch — the augmentation for the
// ForgetCluster live-launch kill branch: cluster removal must
// SIGKILL any in-flight launch BEFORE dropping the key (previously the handle was
// dropped without a kill → orphaned process). Drive a hanging launch, wait for it
// to register, then ForgetCluster: the in-flight request must fail and the registry
// key must be gone. Companion to the cooldown/timer ForgetCluster tests, which only
// cover the prune branches — this covers the live-cancel branch.
func TestEngine_ForgetCluster_CancelsLiveLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	const clusterID = "forget-live-cluster"

	cfg := hangingPlugin(t)
	// Launch via the eager GetCredsEager (lazy WrapperFor deleted). The
	// hanging plugin keeps the launch registered until ForgetCluster kills it.
	errCh := make(chan error, 1)
	go func() {
		_, launchErr := e.GetCredsEager(context.Background(), true, true, clusterID, cfg, nil, CooldownOpts{})
		errCh <- launchErr
	}()

	waitLaunchRegistered(t, e, clusterID, 1)
	e.ForgetCluster(clusterID) // must cancel the live launch BEFORE dropping the key

	select {
	case reqErr := <-errCh:
		if reqErr == nil {
			t.Fatalf("ForgetCluster must fail the in-flight launch (live launch killed)")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("ForgetCluster did not unblock the live launch within 10s (orphan)")
	}
	e.signMu.Lock()
	n := len(e.liveLaunches[clusterID])
	e.signMu.Unlock()
	if n != 0 {
		t.Fatalf("ForgetCluster must drop the registry key, got %d entries", n)
	}
}

// TestEngine_ForgetCluster_EmptyRegistry_NoOp — the nil-safe / empty-registry no-op:
// ForgetCluster on a cluster with no live launches (and an engine that never saw it)
// must not panic and must leave the map empty. Guards the len==0 collect branch.
func TestEngine_ForgetCluster_EmptyRegistry_NoOp(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	e.ForgetCluster("never-seen-cluster") // no panic, no-op
	e.signMu.Lock()
	n := len(e.liveLaunches["never-seen-cluster"])
	e.signMu.Unlock()
	if n != 0 {
		t.Fatalf("ForgetCluster on an unknown cluster must stay empty, got %d", n)
	}
}

// TestEngine_ProbeCluster_Ordering_DoesNotSelfKill — fire CancelAllForCluster on an
// empty registry FIRST (no launch yet), THEN drive a launch; the new launch must
// survive (mirrors cluster.go ordering: CancelAll runs before the probe's own
// launch is created).
func TestEngine_ProbeCluster_Ordering_DoesNotSelfKill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	t.Cleanup(e.Shutdown)
	const clusterID = "ordering-cluster"
	// CancelAll BEFORE any launch — exactly the probe ordering (cancel, then spawn).
	e.CancelAllForCluster(clusterID) // no-op, no panic, no marker
	silent := &clientcmdapi.ExecConfig{
		Command:         "sh",
		Args:            []string{"-c", tokenScript("tok-ordering")},
		APIVersion:      execAPIV1,
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}
	// The launch created AFTER CancelAll must SUCCEED (not be killed by the prior CancelAll).
	if err := driveOnce(t, e, clusterID, true, silent); err != nil {
		t.Fatalf("a launch created AFTER CancelAllForCluster must survive, got %v", err)
	}
}

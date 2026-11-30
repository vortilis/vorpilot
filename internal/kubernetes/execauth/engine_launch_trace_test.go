// engine_launch_trace_test.go — unit coverage for the launch trace: the
// liveLaunches registry now carries per-launch metadata (start time, plugin
// command, the *exec.Cmd) so every completion site can report how long the plugin
// ran, its PID and its exit code.
//
// Two things are pinned here, both of which are
// places this could silently go wrong:
//
//   - The registry still behaves exactly as required after the value type
//     changed from a bare CancelFunc to *liveLaunch: entries appear, self-clean,
//     deregister idempotently, and CancelAllForCluster still cancels every live
//     launch (it now reads .cancel out of the struct).
//   - markLaunchCooldown logs ONCE PER EPISODE, not once per launch. The old
//     behaviour emitted a TypedError on every launch — dozens of ERROR lines on a
//     large kubeconfig for an entirely routine event.
package execauth

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// TestRegisterLaunch_CarriesTraceMetadata: a registered launch keeps the cancel
// AND the metadata the completion log needs, and deregistering prunes the inner
// map so repeated launches cannot grow liveLaunches (the leak guard,
// re-asserted on the new value type).
func TestRegisterLaunch_CarriesTraceMetadata(t *testing.T) {
	e := newTestEngine(t, time.Second, 20*time.Millisecond)
	const cluster = "trace-cluster"

	cmd := exec.Command("true")
	id := e.registerLaunch(cluster, func() {}, "kubelogin", cmd)

	e.signMu.Lock()
	entry := e.liveLaunches[cluster][id]
	e.signMu.Unlock()

	if entry == nil {
		t.Fatalf("registerLaunch must store an entry under (%s, %d)", cluster, id)
	}
	if entry.cancel == nil {
		t.Errorf("entry must keep the cancel — it is the kill handle")
	}
	if entry.cmd != cmd {
		t.Errorf("entry must keep the very *exec.Cmd handed to the fork (PID/exit source)")
	}
	if entry.name != "kubelogin" {
		t.Errorf("entry.name = %q, want the plugin command", entry.name)
	}
	if entry.started.IsZero() {
		t.Errorf("entry.started must be stamped — it is the only duration base")
	}

	// A launch that never started reports the honest "unknown" values rather than
	// panicking on nil Process / ProcessState.
	if got := entry.pid(); got != 0 {
		t.Errorf("pid() on a never-started cmd = %d, want 0", got)
	}
	if got := entry.exitCode(); got != -1 {
		t.Errorf("exitCode() on a never-started cmd = %d, want -1", got)
	}

	e.deregisterLaunch(cluster, id)
	e.signMu.Lock()
	_, clusterStillPresent := e.liveLaunches[cluster]
	e.signMu.Unlock()
	if clusterStillPresent {
		t.Errorf("deregisterLaunch must prune the empty inner map (leak guard)")
	}

	// Idempotent: the fork's onLaunchDone can fire against an entry a kill site
	// already dropped.
	e.deregisterLaunch(cluster, id)
}

// TestCancelAllForCluster_CancelsEveryLaunch: the collect-under-lock /
// invoke-outside-lock path still reaches every registered cancel after the value
// type change, and clears the cluster's entries.
func TestCancelAllForCluster_CancelsEveryLaunch(t *testing.T) {
	e := newTestEngine(t, time.Second, 20*time.Millisecond)
	const cluster = "multi-launch"

	cancelled := make(chan struct{}, 3)
	for i := 0; i < 3; i++ {
		e.registerLaunch(cluster, func() { cancelled <- struct{}{} }, "aws", exec.Command("true"))
	}

	e.CancelAllForCluster(cluster)

	for i := 0; i < 3; i++ {
		select {
		case <-cancelled:
		default:
			t.Fatalf("CancelAllForCluster must invoke every registered cancel (got %d of 3)", i)
		}
	}

	e.signMu.Lock()
	n := len(e.liveLaunches[cluster])
	e.signMu.Unlock()
	if n != 0 {
		t.Errorf("liveLaunches[%s] = %d entries after CancelAllForCluster, want 0", cluster, n)
	}
}

// TestMarkLaunchCooldown_LogsOncePerEpisode: the first arm (clear→armed) is the
// signal — a cluster's sign-in just died. Re-launches inside the same still-armed
// episode must stay silent; only a ClearCooldown (silent refresh / ProbeCluster
// success) starts a new episode that may log again.
func TestMarkLaunchCooldown_LogsOncePerEpisode(t *testing.T) {
	rec := &recordingLogger{}
	e := NewEngine(context.Background(), time.Second, 20*time.Millisecond, time.Second, rec)
	const cluster = "flapping"

	e.markLaunchCooldown(cluster, 0)
	if got := rec.warnCount(); got != 1 {
		t.Fatalf("fresh arm must log exactly once, got %d lines", got)
	}

	// Re-launch inside the SAME episode (cooldown still armed) — no new line.
	e.markLaunchCooldown(cluster, 0)
	e.markLaunchCooldown(cluster, 0)
	if got := rec.warnCount(); got != 1 {
		t.Fatalf("re-arms inside one episode must stay silent, got %d lines", got)
	}

	// A cleared cooldown ends the episode; the next launch is a new one.
	e.ClearCooldown(cluster)
	e.markLaunchCooldown(cluster, 0)
	if got := rec.warnCount(); got != 2 {
		t.Fatalf("a launch after ClearCooldown starts a new episode and must log, got %d lines", got)
	}
}

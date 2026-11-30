//go:build unix

// exec_reaper_test.go — reaper behavior tests.
// Four cases with an injected clock + real marked children:
//
//  1. reaper kills a marked plugin+subtree older than threshold (injected clock)
//  2. reaper does NOT kill a young marked process (threshold floor > 300s)
//  3. reaper does NOT kill an unmarked (non-Scout) process (marker-keyed)
//  4. reaper janitor exits on Stop()/ctx-cancel (goleak)
//
// POSIX-only (real sh children + process-group kill); mirrors the Windows skip in
// engine_marker_kill_test.go. The Windows reaper (exec_reaper_windows.go) is gated
// by the GOOS=windows cross-compile, not a behavioural test here.
package execauth

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"go.uber.org/goleak"
)

// fakeClock is the injectable clock for the age threshold (no real waiting).
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

// sleeperBin builds (once per test binary) a tiny Go "sleep 120s" helper into a
// temp dir. A compiled, non-system Mach-O is required on macOS: the kernel's
// KERN_PROCARGS2 suppresses the environment block for SIP-protected SYSTEM binaries
// like /bin/sleep, but exposes it for an ordinary user binary (exactly the
// gcloud/tsh class the reaper targets in production). On Linux any binary works
// (/proc/<pid>/environ is readable regardless), so the same helper is used.
func sleeperBin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "sleeper.go")
	const prog = "package main\nimport \"time\"\nfunc main(){ time.Sleep(120*time.Second) }\n"
	if err := os.WriteFile(src, []byte(prog), 0o600); err != nil {
		t.Fatalf("write sleeper src: %v", err)
	}
	bin := filepath.Join(dir, "sleeper")
	out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput()
	if err != nil {
		t.Fatalf("build sleeper: %v\n%s", err, out)
	}
	return bin
}

// spawnMarkedChild starts the compiled sleeper in its own process group with the
// given env (marker or not) and returns its pid. Reaped via t.Cleanup.
func spawnMarkedChild(t *testing.T, bin string, env []string) int {
	t.Helper()
	cmd := exec.Command(bin)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		t.Fatalf("spawn child: %v", err)
	}
	pid := cmd.Process.Pid
	// Reap asynchronously: a SIGKILLed child becomes a ZOMBIE until Wait()ed, and
	// Kill(zombiePid, 0) still succeeds (reports "alive"). Waiting in a goroutine
	// reaps it promptly so the alive() probe flips to ESRCH after a real kill.
	waited := make(chan struct{})
	go func() {
		_, _ = cmd.Process.Wait()
		close(waited)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
		}
	})
	return pid
}

// alive reports whether pid is still alive (signal 0 probe). ESRCH → dead.
func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func skipNonPOSIX(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("reaper behavioural tests are POSIX-only (Windows is the cross-compile gate)")
	}
}

// newReaperForTest builds a reaper with a unique marker + tiny interval + the given
// threshold, clock injectable.
func newReaperForTest(marker string, threshold time.Duration, clk reaperClock) *ExecReaper {
	return &ExecReaper{
		interval:  50 * time.Millisecond,
		threshold: threshold,
		marker:    marker,
		clock:     clk,
		log:       noopLogger{},
		done:      make(chan struct{}),
	}
}

// TestReaper_KillsMarkedSubtree (case 1): a marked child older than threshold (per
// the injected clock) is killed by a sweep.
func TestReaper_KillsMarkedSubtree(t *testing.T) {
	skipNonPOSIX(t)
	const marker = "scout-test-kill-old"
	bin := sleeperBin(t)
	pid := spawnMarkedChild(t, bin, []string{reaperMarkerKey + "=" + marker})

	// Wait until the child appears in the enumeration (its env is readable).
	if !waitForEnumerated(marker, pid, 3*time.Second) {
		t.Fatalf("marked child pid=%d must be enumerated", pid)
	}
	// Clock far in the FUTURE so the child's real start time is > threshold old.
	clk := &fakeClock{now: time.Now().Add(48 * time.Hour)}
	r := newReaperForTest(marker, 4*time.Hour, clk)

	r.sweep(context.Background())

	if !waitForDead(pid, 3*time.Second) {
		t.Fatalf("a marked process older than threshold must be reaped (pid=%d still alive)", pid)
	}
}

// TestReaper_SparesYoungMarked (case 2): a marked child YOUNGER than threshold
// survives a sweep (no false-positive on an in-flight login; floor > 300s).
func TestReaper_SparesYoungMarked(t *testing.T) {
	skipNonPOSIX(t)
	const marker = "scout-test-spare-young"
	bin := sleeperBin(t)
	pid := spawnMarkedChild(t, bin, []string{reaperMarkerKey + "=" + marker})
	if !waitForEnumerated(marker, pid, 3*time.Second) {
		t.Fatalf("marked child pid=%d must be enumerated", pid)
	}
	// Real now → the child is seconds old, well under the 4h threshold.
	r := newReaperForTest(marker, 4*time.Hour, realClock{})
	r.sweep(context.Background())

	time.Sleep(100 * time.Millisecond)
	if !alive(pid) {
		t.Fatalf("a young marked process must survive (threshold floor > 300s)")
	}
}

// TestReaper_SparesUnmarked (case 3): an unmarked process is untouched — enumeration
// keys strictly on the marker.
func TestReaper_SparesUnmarked(t *testing.T) {
	skipNonPOSIX(t)
	const marker = "scout-test-marker-strict"
	// Child WITHOUT the marker.
	bin := sleeperBin(t)
	pid := spawnMarkedChild(t, bin, []string{"SOMETHING_ELSE=1"})
	// Far-future clock so age is never the reason it survives — only the marker is.
	clk := &fakeClock{now: time.Now().Add(48 * time.Hour)}
	r := newReaperForTest(marker, 4*time.Hour, clk)
	r.sweep(context.Background())

	time.Sleep(100 * time.Millisecond)
	if !alive(pid) {
		t.Fatalf("an unmarked process must NOT be reaped (marker-keyed enumeration)")
	}
}

// TestReaper_StopExitsGoroutine (case 4, goleak): the daily ticker goroutine
// terminates on Stop() — no goroutine leak.
func TestReaper_StopExitsGoroutine(t *testing.T) {
	defer goleak.VerifyNone(t)
	r := newReaperForTest("scout-test-goleak", 4*time.Hour, realClock{})
	r.Start(context.Background())
	// Let the ticker spin at least once, then Stop and assert it drained.
	time.Sleep(120 * time.Millisecond)
	r.Stop()
	// Stop blocks on <-r.done; a second Stop is a nil-safe no-op.
	r.Stop()
}

// TestNewExecReaper_ReadsEnvKnobs (AUGMENT): the production constructor reads
// interval + threshold ONCE from the SCOUT_EXEC_REAPER_* knobs and binds the
// engine-instance marker. The baseline reaper tests build via the struct-literal
// newReaperForTest helper, so the real newExecReaper wiring (and its nil-log →
// noopLogger fallback) was never exercised. Closes that gap.
func TestNewExecReaper_ReadsEnvKnobs(t *testing.T) {
	t.Setenv("SCOUT_EXEC_REAPER_INTERVAL_SECONDS", "111")
	t.Setenv("SCOUT_EXEC_REAPER_THRESHOLD_SECONDS", "222")

	r := newExecReaper("scout-instance-marker", nil) // nil log → noopLogger fallback
	if r == nil {
		t.Fatal("newExecReaper returned nil")
	}
	if r.interval != 111*time.Second {
		t.Fatalf("interval = %v, want 111s (from ENV knob)", r.interval)
	}
	if r.threshold != 222*time.Second {
		t.Fatalf("threshold = %v, want 222s (from ENV knob)", r.threshold)
	}
	if r.marker != "scout-instance-marker" {
		t.Fatalf("marker = %q, want the engine-instance marker", r.marker)
	}
	if r.log == nil {
		t.Fatal("a nil logger must fall back to noopLogger, not stay nil")
	}
	if r.done == nil {
		t.Fatal("done channel must be initialised so Stop() can block on it")
	}
}

// TestReaper_SweepNoMatchesIsNoop (AUGMENT): a sweep that enumerates nothing
// (marker matches no live process — the server/Silent no-op case) returns cleanly
// and logs no kill. Exercises the sweep loop's zero-iteration path + the killed==0
// branch (no summary log) without spawning a child.
func TestReaper_SweepNoMatchesIsNoop(t *testing.T) {
	skipNonPOSIX(t)
	r := newReaperForTest("scout-test-no-such-marker-xyz", 4*time.Hour, realClock{})
	// Must not panic / kill anything; purely a clean no-op.
	r.sweep(context.Background())
}

// waitForEnumerated polls the real enumerator until pid (carrying marker) appears.
func waitForEnumerated(marker string, pid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		for _, p := range enumerateMarkedDescendants(marker) {
			if p.pid == pid {
				return true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// waitForDead polls until pid is gone.
func waitForDead(pid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !alive(pid) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

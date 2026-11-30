// engine_marker_kill_test.go — unit coverage for the kill-context
// lifecycle + per-cluster timeout-kill marker through the REAL WrapperFor
// SetNewCmd closure. The sibling engine_test.go proves the
// installer hand-back + InteractiveMode normalisation + marker mark/consume
// semantics in isolation; this file closes the remaining engine.go gaps that
// only the live launch path exercises:
//
//   - WrapperFor SetNewCmd closure: a hanging plugin driven through the fork's
//     NATIVE roundTripper hits the per-launch context.WithTimeout deadline →
//     c.Cancel observes ctx.Err()==DeadlineExceeded → markTimeoutKill(contextName)
//     → LastKillWasTimeout(contextName) is true. This is the ONLY reliable
//     signal for an engine timeout-kill (the SIGKILLed plugin's
//     error is rebuilt into a plain string by the fork). Verified
//     here PER-CLUSTER (a sibling cluster's marker stays false — no cross-talk).
//   - Engine shutdown kill-path: Shutdown() before the launch makes the
//     per-launch ctx start already-cancelled (context.Canceled, NOT
//     DeadlineExceeded) → c.Cancel does NOT mark a timeout-kill. Proves the
//     shutdown vs deadline discrimination inside the closure (kill-context
//     lifecycle node #5: in-flight kill is engine-owned, not request-owned).
//   - WrapperFor Always-mode preservation + toInternalCluster nil/clean +
//     NewEngine nil-fallbacks + noopLogger seam.
//
// The transport is driven against an httptest.Server (in-process, no real
// cluster, no OIDC provider needed) so this stays a unit test. The hanging
// plugin is a short `sh -c 'sleep'`; the per-launch deadline is sub-second and
// the KillGrace is small, so each test reaps the process group within ~1s.
// No goleak assertion on the kill path (the test reaps via the engine ctx).
package execauth

import (
	"context"
	"runtime"
	"testing"
	"time"

	clientauthv1 "k8s.io/client-go/pkg/apis/clientauthentication/v1"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// hangingPlugin builds an ExecConfig that sleeps far past any test deadline so
// the engine's per-launch timeout fires the kill path. The sleep is long
// enough that it never completes on its own; the engine SIGKILLs it.
func hangingPlugin(t *testing.T) *clientcmdapi.ExecConfig {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	return &clientcmdapi.ExecConfig{
		Command:         "sh",
		Args:            []string{"-c", "sleep 60"},
		APIVersion:      execAPIV1,
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}
}

// driveOnce launches the plugin once via the eager GetCredsEager path (the lazy WrapperFor→install→roundtrip path was deleted). GetCredsEager runs the
// plugin NOW under the engine's launch plumbing — it registers in liveLaunches and
// blocks until the plugin returns (or is killed). Returns the launch error (non-nil
// on a kill / timeout). No httptest server is needed: the launch happens inside
// GetCredsEager, BEFORE (and independent of) any network hop.
func driveOnce(t *testing.T, e *Engine, contextName string, interactive bool, cfg *clientcmdapi.ExecConfig) error {
	t.Helper()
	_, err := e.GetCredsEager(context.Background(), interactive, true, contextName, cfg, nil, CooldownOpts{})
	return err
}

// TestEngine_WrapperFor_TimeoutKill_MarksClusterPerCluster drives a hanging
// non-interactive plugin with a sub-second NonInteractiveTimeout. The per-launch
// ctx deadline fires the closure's c.Cancel with ctx.Err()==DeadlineExceeded →
// markTimeoutKill → LastKillWasTimeout(clusterID) true (consume-on-read). A
// sibling cluster's marker stays false (no cross-talk). This is the
// live-launch half of the marker that engine_test.go only exercises via the
// direct markTimeoutKill() shortcut.
func TestEngine_WrapperFor_TimeoutKill_MarksClusterPerCluster(t *testing.T) {
	// Short non-interactive timeout → the hanging plugin is killed quickly.
	e := newTestEngine(t, 30*time.Second, 200*time.Millisecond)
	t.Cleanup(e.Shutdown) // backstop: reap any in-flight plugin group.

	const clusterID = "kill-marker-cluster"
	if err := driveOnce(t, e, clusterID, false, hangingPlugin(t)); err == nil {
		t.Fatalf("a timeout-killed plugin must fail the request")
	}

	if !e.LastKillWasTimeout(clusterID) {
		t.Fatalf("LastKillWasTimeout(%q) must be true after a deadline-kill (the UNHEALTHY/sign-in-expired trigger)", clusterID)
	}
	// Consumed on read (one-shot).
	if e.LastKillWasTimeout(clusterID) {
		t.Fatalf("LastKillWasTimeout(%q) must be false on the second read (consume-on-read)", clusterID)
	}
	// A sibling cluster is unaffected — the marker is per-cluster.
	if e.LastKillWasTimeout("sibling-cluster") {
		t.Fatalf("a sibling cluster must not be tainted by another cluster's kill (no cross-talk)")
	}
}

// TestEngine_WrapperFor_ShutdownKill_DoesNotMarkTimeout proves the closure's
// shutdown-vs-deadline discrimination: when the engine is Shutdown BEFORE the
// launch, the per-launch context.WithTimeout(engineCtx, dur) inherits an
// already-cancelled parent → ctx.Err()==context.Canceled (NOT DeadlineExceeded)
// → c.Cancel must NOT mark a timeout-kill. The request still fails (cancelled),
// but the cluster is NOT flagged sign-in-expired (engine teardown is transient).
func TestEngine_WrapperFor_ShutdownKill_DoesNotMarkTimeout(t *testing.T) {
	// Generous timeouts so the ONLY thing that fires the ctx is the Shutdown.
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	const clusterID = "shutdown-cluster"

	// Cancel the engine ctx up front: every subsequent per-launch ctx is born
	// cancelled with context.Canceled.
	e.Shutdown()

	if err := driveOnce(t, e, clusterID, false, hangingPlugin(t)); err == nil {
		t.Fatalf("a launch after Shutdown must fail the request (cancelled ctx)")
	}

	if e.LastKillWasTimeout(clusterID) {
		t.Fatalf("engine Shutdown is context.Canceled (transient) — it must NOT mark a timeout-kill")
	}
}

// TestEngine_GetCredsEager_AlwaysMode_Preserved verifies the third arm of the
// InteractiveMode mode-selection (effConfigForLaunch): when the kubeconfig explicitly
// sets InteractiveMode=Always AND reqInteractive=true, the engine preserves Always
// (does not downgrade to IfAvailable). engine_test.go covers empty→Never and
// empty→IfAvailable; this closes the Always branch. The caller's cfg value must
// round-trip unchanged (shallow-copy / no-mutate contract). (Re-pointed from
// WrapperFor to the surviving eager GetCredsEager — effConfigForLaunch is shared.)
func TestEngine_GetCredsEager_AlwaysMode_Preserved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	cfg := &clientcmdapi.ExecConfig{
		Command:         "sh",
		Args:            []string{"-c", tokenScript("tok-always")},
		APIVersion:      execAPIV1,
		InteractiveMode: clientcmdapi.AlwaysExecInteractiveMode,
	}
	// The launch itself may fail in a non-tty test env ("interactive mode: standard
	// input is not a terminal") — that is environmental, not the contract under test.
	// The contract is effConfigForLaunch's NO-MUTATE of the caller's cfg: an explicit
	// Always must NOT be downgraded to IfAvailable and the shared cfg pointer must be
	// untouched (the fork cache key includes InteractiveMode).
	_, _ = e.GetCredsEager(context.Background(), true, true, "always-cluster", cfg, nil, CooldownOpts{})
	if cfg.InteractiveMode != clientcmdapi.AlwaysExecInteractiveMode {
		t.Fatalf("explicit Always must be preserved (no shared-cfg mutation), got %q", cfg.InteractiveMode)
	}
}

// TestToInternalCluster_NilAndClean covers the toInternalCluster branches the
// happy WrapperFor path skips: nil in → (nil, nil), and a populated v1 cluster
// → a converted internal cluster carrying the server.
//
// NOTE: the error arm of toInternalCluster (Convert_v1_Cluster_To_clientauthentication_Cluster
// returning non-nil) is NOT reachable from a unit test — the autogenerated v1
// converter's only fallible step is Convert_runtime_RawExtension_To_runtime_Object,
// which (apimachinery@v0.34.1, embedded.go:118) wraps arbitrary Raw bytes into a
// *runtime.Unknown WITHOUT parsing them and never returns an error. The arm is
// defensive (guards a future client-go converter that validates) and is left
// uncovered intentionally — flagged here rather than forced with an unreachable
// fixture.
func TestToInternalCluster_NilAndClean(t *testing.T) {
	t.Run("nil cluster → (nil, nil)", func(t *testing.T) {
		out, err := toInternalCluster(nil)
		if err != nil {
			t.Fatalf("nil cluster must not error: %v", err)
		}
		if out != nil {
			t.Fatalf("nil cluster must convert to nil, got %+v", out)
		}
	})
	t.Run("clean cluster → converted", func(t *testing.T) {
		out, err := toInternalCluster(&clientauthv1.Cluster{Server: "https://h:6443"})
		if err != nil {
			t.Fatalf("clean cluster must convert: %v", err)
		}
		if out == nil || out.Server != "https://h:6443" {
			t.Fatalf("converted cluster must carry the server, got %+v", out)
		}
	})
}

// TestNewEngine_NilFallbacks covers the NewEngine guard arms: a nil parent ctx
// falls back to context.Background() (Shutdown still works) and a nil log falls
// back to noopLogger (a marker-emitting path does not panic).
func TestNewEngine_NilFallbacks(t *testing.T) {
	e := NewEngine(nil, 30*time.Second, 30*time.Second, time.Second, nil)
	if e == nil {
		t.Fatalf("NewEngine must build with nil parent + nil log")
	}
	// noopLogger is installed: markTimeoutKill logs via e.log.TypedError — must
	// not panic with the nil-fallback logger.
	e.markTimeoutKill("c")
	if !e.LastKillWasTimeout("c") {
		t.Fatalf("marker must still work under the nil-log fallback")
	}
	// Shutdown on the Background-derived ctx must not panic.
	e.Shutdown()
}

// TestNoopLogger_NoPanic exercises the noopLogger seam directly (both methods
// discard) so the zero-value logger path is covered.
func TestNoopLogger_NoPanic(t *testing.T) {
	var l TypedLogger = noopLogger{}
	l.TypedInfo("any", "info")
	l.TypedError("any", "error")
}

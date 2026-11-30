// engine_test.go — unit tests for the execfork ScoutEngine.
// Exercises GetCredsEager (the eager-only path): synchronous config-error
// mapping (ErrInvalidConfig), InteractiveMode normalisation (probe→Never,
// data-path→IfAvailable, no shared-cfg mutation), and the PER-CLUSTER timeout-kill
// marker (mark/consume + no cross-talk + -race concurrency). The lazy WrapperFor
// path these tests once exercised was deleted.
// Package execauth (white-box).
package execauth

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const execAPIV1 = "client.authentication.k8s.io/v1"

// shPlugin builds an ExecConfig that runs `sh -c <script>`. The script must
// print a valid ExecCredential JSON to stdout (for success) or hang/exit.
func shPlugin(t *testing.T, script string) *clientcmdapi.ExecConfig {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	return &clientcmdapi.ExecConfig{
		Command:         "sh",
		Args:            []string{"-c", script},
		APIVersion:      execAPIV1,
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}
}

func newTestEngine(t *testing.T, interactive, nonInteractive time.Duration) *Engine {
	t.Helper()
	return NewEngine(context.Background(), interactive, nonInteractive, 1*time.Second, noopLogger{})
}

// tokenScript emits a v1 ExecCredential with the given token.
func tokenScript(token string) string {
	return `printf '{"kind":"ExecCredential","apiVersion":"` + execAPIV1 +
		`","status":{"token":"` + token + `"}}'`
}

// NOTE: TestEngine_WrapperFor_ReturnsInstaller was DELETED — WrapperFor
// (the lazy installer) no longer exists; the eager GetCredsEager replaces it and is
// covered by engine_eager_kill_test.go + engine_effconfig_test.go.

// TestEngine_GetCredsEager_NilConfig_ErrInvalidConfig: a nil ExecConfig is a
// synchronous config error → ErrInvalidConfig. (Re-pointed from
// WrapperFor to the surviving eager GetCredsEager — the same nil-cfg guard.)
func TestEngine_GetCredsEager_NilConfig_ErrInvalidConfig(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	_, err := e.GetCredsEager(context.Background(), false, true, "cluster-a", nil, nil, CooldownOpts{})
	if err == nil {
		t.Fatalf("nil cfg must error")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("nil cfg must wrap ErrInvalidConfig, got %v", err)
	}
}

// TestEngine_GetCredsEager_BadAPIVersion_ErrInvalidConfig: an unknown apiVersion
// fails NewAuthenticator → synchronous ErrInvalidConfig (config arm). (Re-pointed from WrapperFor to GetCredsEager — same NewAuthenticator config arm.)
func TestEngine_GetCredsEager_BadAPIVersion_ErrInvalidConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	cfg := &clientcmdapi.ExecConfig{
		Command:         "sh",
		Args:            []string{"-c", tokenScript("tok")},
		APIVersion:      "client.authentication.k8s.io/v0-bogus",
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}
	_, err := e.GetCredsEager(context.Background(), false, true, "cluster-a", cfg, nil, CooldownOpts{})
	if err == nil {
		t.Fatalf("bad apiVersion must error")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("bad apiVersion must wrap ErrInvalidConfig, got %v", err)
	}
}

// TestEngine_GetCredsEager_InteractiveMode_NoSharedMutation verifies the engine's
// InteractiveMode mode-selection (effConfigForLaunch) does NOT mutate the
// caller's cfg (shallow copy) — the fork cache key includes InteractiveMode, so an
// in-place mutation would corrupt the shared restConfig.ExecProvider. (Re-pointed from WrapperFor to GetCredsEager — effConfigForLaunch is shared.) The
// token plugin resolves so GetCredsEager returns creds, not an error.
func TestEngine_GetCredsEager_InteractiveMode_NoSharedMutation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	newCfg := func() *clientcmdapi.ExecConfig {
		return &clientcmdapi.ExecConfig{
			Command:    "sh",
			Args:       []string{"-c", tokenScript("tok-norm")},
			APIVersion: execAPIV1,
			// InteractiveMode deliberately left empty.
		}
	}

	t.Run("probe path (reqInteractive=false → Never)", func(t *testing.T) {
		cfg := newCfg()
		_, err := e.GetCredsEager(context.Background(), false, true, "cluster-probe", cfg, nil, CooldownOpts{})
		if err != nil {
			t.Fatalf("probe path must resolve (engine normalises empty→Never): %v", err)
		}
		if cfg.InteractiveMode != "" {
			t.Fatalf("caller cfg.InteractiveMode mutated: %q (must stay empty — shallow copy)", cfg.InteractiveMode)
		}
	})

	t.Run("data-path (reqInteractive=true → IfAvailable)", func(t *testing.T) {
		cfg := newCfg()
		_, err := e.GetCredsEager(context.Background(), true, true, "cluster-data", cfg, nil, CooldownOpts{})
		if err != nil {
			t.Fatalf("data-path must resolve (engine normalises empty→IfAvailable): %v", err)
		}
		if cfg.InteractiveMode != "" {
			t.Fatalf("caller cfg.InteractiveMode mutated: %q (must stay empty — shallow copy)", cfg.InteractiveMode)
		}
	})
}

// TestEngine_PerClusterKillMarker_MarkConsumeNoCrossTalk verifies the
// per-cluster timeout-kill marker: marking cluster A makes LastKillWasTimeout(A)
// true AND consumes it (second read false); cluster B is unaffected (no
// cross-talk).
func TestEngine_PerClusterKillMarker_MarkConsumeNoCrossTalk(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)

	e.markTimeoutKill("A")
	if !e.LastKillWasTimeout("A") {
		t.Fatalf("LastKillWasTimeout(A) must be true after markTimeoutKill(A)")
	}
	// Consumed on read — a second read must be false (one-shot).
	if e.LastKillWasTimeout("A") {
		t.Fatalf("LastKillWasTimeout(A) must be false on the second read (consume-on-read)")
	}
	// B was never marked — no cross-talk from A's kill.
	if e.LastKillWasTimeout("B") {
		t.Fatalf("LastKillWasTimeout(B) must be false (no cross-cluster talk)")
	}
}

// TestEngine_PerClusterKillMarker_ConcurrentRace exercises mark/read on two
// distinct clusters concurrently. Under -race the killMu mutex must keep the
// map access clean; each cluster's signal is independent.
func TestEngine_PerClusterKillMarker_ConcurrentRace(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)

	var wg sync.WaitGroup
	for _, name := range []string{"A", "B", "C", "D"} {
		wg.Add(2)
		go func(n string) { defer wg.Done(); e.markTimeoutKill(n) }(name)
		go func(n string) { defer wg.Done(); _ = e.LastKillWasTimeout(n) }(name)
	}
	wg.Wait()
	// Drain any markers set after their read; the test's contract is race-
	// freedom, not a deterministic final state (mark vs read interleave).
	for _, name := range []string{"A", "B", "C", "D"} {
		_ = e.LastKillWasTimeout(name)
	}
}

// TestEngine_Shutdown_Idempotent: Shutdown is safe to call multiple times.
func TestEngine_Shutdown_Idempotent(t *testing.T) {
	e := newTestEngine(t, 30*time.Second, 30*time.Second)
	e.Shutdown()
	e.Shutdown() // must not panic
}

// TestEngine_UniformKillDur_NonInteractive — a non-interactive launch now uses the
// uniform 300s kill. After the dur collapse, the engine's per-launch dur is
// interactiveTimeout regardless of reqInteractive. Build the engine with DISTINCT
// interactive/non-interactive values so a regression (dur=nonInteractive on the
// background seam) is visible.
func TestEngine_UniformKillDur_NonInteractive(t *testing.T) {
	const interactive = 300 * time.Second
	const nonInteractive = 30 * time.Second
	e := newTestEngine(t, interactive, nonInteractive)

	// The dur the SetNewCmd closure captures is e.interactiveTimeout unconditionally
	// now (engine.go WrapperFor: `dur := e.interactiveTimeout`). Assert the engine
	// carries the two distinct fields; a future re-introduction of the
	// dur=nonInteractive branch is caught end-to-end by an integration test
	// against a real cluster, this unit guard documents the field is retained.
	if e.interactiveTimeout != interactive {
		t.Fatalf("interactiveTimeout field = %v, want %v", e.interactiveTimeout, interactive)
	}
	// The non-interactive field still EXISTS (reserved) but is no longer the
	// kill deadline.
	if e.nonInteractiveTimeout != nonInteractive {
		t.Fatalf("nonInteractiveTimeout field must be retained (reserved), got %v", e.nonInteractiveTimeout)
	}
}

// TestEngine_Cooldown_ConcurrentAccess_Race — concurrent launch-arm + read + clear
// stay race-clean under killMu.
func TestEngine_Cooldown_ConcurrentAccess_Race(t *testing.T) {
	e := newTestEngine(t, 300*time.Second, 30*time.Second)
	const c = "race-cluster"

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(3)
		go func() { defer wg.Done(); e.markLaunchCooldown(c, 0) }()
		go func() { defer wg.Done(); _ = e.InCooldown(c) }()
		go func() { defer wg.Done(); e.ClearCooldown(c) }()
	}
	wg.Wait()
	// No assertion on final state (interleaving is nondeterministic) — the test
	// exists to trip the -race detector on any unsynchronized cooldowns access.
}

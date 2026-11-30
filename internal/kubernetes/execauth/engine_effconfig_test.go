// engine_effconfig_test.go — coverage for effConfigForLaunch, the DRY
// launch-config builder (used only by
// GetCredsEager — the lazy WrapperFor sharer was deleted). The baseline tests exercise it transitively through real plugin
// launches; these cases assert its TWO contracts DIRECTLY, fast + POSIX-agnostic
// (no subprocess):
//
//  1. The durable reaper marker (SCOUT_EXEC_REAPER_MARKER=<instance>)
//     is appended to the effective Env — the ONE seam the OS-reaper later keys on.
//  2. Copy-safety: the shared restConfig cfg is NEVER mutated in place
//     (InteractiveMode + Env both land on a COPY) — the fork cache-key integrity
//     lesson. Plus all three InteractiveMode arms (probe→Never, data→IfAvailable,
//     explicit Always preserved) on the pure helper.
//
// Package execauth (white-box).
package execauth

import (
	"context"
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// markerValue returns the value of the reaper-marker env var in cfg.Env, or "".
func markerValue(cfg *clientcmdapi.ExecConfig) string {
	for _, ev := range cfg.Env {
		if ev.Name == reaperMarkerKey {
			return ev.Value
		}
	}
	return ""
}

func TestEffConfigForLaunch_AppendsReaperMarker(t *testing.T) {
	e := NewEngine(context.Background(), 300*time.Second, 5*time.Second, time.Second, noopLogger{})
	cfg := &clientcmdapi.ExecConfig{
		Command:         "kubectl",
		APIVersion:      execAPIV1,
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
		Env:             []clientcmdapi.ExecEnvVar{{Name: "PRE_EXISTING", Value: "keep"}},
	}

	eff := e.effConfigForLaunch(cfg, false)

	// The durable marker rides the effective Env and equals the engine's
	// per-instance marker (what the reaper enumerates on).
	if got := markerValue(eff); got != e.reaperMarker {
		t.Fatalf("effConfig marker = %q, want engine marker %q", got, e.reaperMarker)
	}
	// Pre-existing env entries survive the append.
	if markerValueByName(eff, "PRE_EXISTING") != "keep" {
		t.Fatalf("pre-existing Env entry must be preserved alongside the marker")
	}
}

// markerValueByName is a small helper for asserting arbitrary env entries.
func markerValueByName(cfg *clientcmdapi.ExecConfig, name string) string {
	for _, ev := range cfg.Env {
		if ev.Name == name {
			return ev.Value
		}
	}
	return ""
}

// TestEffConfigForLaunch_NeverMutatesSharedConfig pins the copy-safety
// contract: effConfigForLaunch must operate on a COPY — the caller's shared
// restConfig.ExecProvider keeps its original InteractiveMode and gets NO marker
// appended to its Env (mutating it would corrupt the fork cache-key + sibling
// callers).
func TestEffConfigForLaunch_NeverMutatesSharedConfig(t *testing.T) {
	e := NewEngine(context.Background(), 300*time.Second, 5*time.Second, time.Second, noopLogger{})
	cfg := &clientcmdapi.ExecConfig{
		Command:         "kubectl",
		APIVersion:      execAPIV1,
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
		Env:             []clientcmdapi.ExecEnvVar{{Name: "A", Value: "1"}},
	}
	origEnvLen := len(cfg.Env)

	eff := e.effConfigForLaunch(cfg, true) // request interactive → would set IfAvailable on the COPY

	if cfg.InteractiveMode != clientcmdapi.NeverExecInteractiveMode {
		t.Fatalf("shared cfg.InteractiveMode was mutated to %q (must stay Never)", cfg.InteractiveMode)
	}
	if len(cfg.Env) != origEnvLen {
		t.Fatalf("shared cfg.Env was mutated (len %d → %d) — marker must land on the copy only", origEnvLen, len(cfg.Env))
	}
	if markerValue(cfg) != "" {
		t.Fatalf("the reaper marker must NOT be appended to the shared cfg.Env")
	}
	// And the copy DID get the marker + the upgraded mode.
	if markerValue(eff) == "" {
		t.Fatalf("the copy must carry the reaper marker")
	}
}

// TestEngine_NewReaper_SingleSourcesMarker pins the single-source
// invariant: Engine.NewReaper builds a reaper bound to THIS engine's durable
// marker, so the reaper's enumeration matches exactly what effConfigForLaunch tags.
// (NewReaper is the NewClusterManager wiring seam; previously 0% covered.)
func TestEngine_NewReaper_SingleSourcesMarker(t *testing.T) {
	e := NewEngine(context.Background(), 300*time.Second, 5*time.Second, time.Second, noopLogger{})
	r := e.NewReaper()
	if r == nil {
		t.Fatal("NewReaper returned nil")
	}
	if r.marker != e.reaperMarker {
		t.Fatalf("reaper marker %q must be single-sourced from the engine marker %q", r.marker, e.reaperMarker)
	}
	// The tag a launch would carry (effConfigForLaunch) MUST equal what the reaper scans.
	eff := e.effConfigForLaunch(&clientcmdapi.ExecConfig{Command: "x", APIVersion: execAPIV1}, false)
	if markerValue(eff) != r.marker {
		t.Fatalf("the launch tag %q must match the reaper's scan marker %q (single-source)", markerValue(eff), r.marker)
	}
}

// TestEffConfigForLaunch_InteractiveModeArms covers all three normalisation arms on
// the pure helper: probe (reqInteractive=false) → Never; data-path empty/Never +
// reqInteractive → IfAvailable; explicit Always + reqInteractive → preserved.
func TestEffConfigForLaunch_InteractiveModeArms(t *testing.T) {
	e := NewEngine(context.Background(), 300*time.Second, 5*time.Second, time.Second, noopLogger{})

	cases := []struct {
		name     string
		inMode   clientcmdapi.ExecInteractiveMode
		reqInter bool
		wantMode clientcmdapi.ExecInteractiveMode
	}{
		{"probe forces Never", clientcmdapi.IfAvailableExecInteractiveMode, false, clientcmdapi.NeverExecInteractiveMode},
		{"data upgrades empty to IfAvailable", "", true, clientcmdapi.IfAvailableExecInteractiveMode},
		{"data upgrades Never to IfAvailable", clientcmdapi.NeverExecInteractiveMode, true, clientcmdapi.IfAvailableExecInteractiveMode},
		{"explicit Always preserved", clientcmdapi.AlwaysExecInteractiveMode, true, clientcmdapi.AlwaysExecInteractiveMode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &clientcmdapi.ExecConfig{Command: "kubectl", APIVersion: execAPIV1, InteractiveMode: tc.inMode}
			eff := e.effConfigForLaunch(cfg, tc.reqInter)
			if eff.InteractiveMode != tc.wantMode {
				t.Fatalf("InteractiveMode = %q, want %q", eff.InteractiveMode, tc.wantMode)
			}
		})
	}
}

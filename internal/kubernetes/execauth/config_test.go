// config_test.go — unit tests for the execfork Engine timeout ENV knobs.
// Verifies default + ENV-override for the interactive,
// non-interactive, and kill-grace deadlines, plus the getEnvInt
// unparseable-value fallback. Also covers the reaper knobs
// (SCOUT_EXEC_REAPER_{INTERVAL,THRESHOLD}_SECONDS) defaults/override/fallback.
package execauth

import (
	"testing"
	"time"
)

func TestInteractiveTimeout_Default(t *testing.T) {
	if got := InteractiveTimeout(); got != 300*time.Second {
		t.Fatalf("InteractiveTimeout default = %v, want 300s", got)
	}
}

func TestInteractiveTimeout_EnvOverride(t *testing.T) {
	t.Setenv("SCOUT_EXEC_AUTH_INTERACTIVE_TIMEOUT_SECONDS", "7")
	if got := InteractiveTimeout(); got != 7*time.Second {
		t.Fatalf("InteractiveTimeout override = %v, want 7s", got)
	}
}

func TestNonInteractiveTimeout_Default(t *testing.T) {
	// Early-detect: default lowered 30→5s (active detect budget, not a kill deadline).
	if got := NonInteractiveTimeout(); got != 5*time.Second {
		t.Fatalf("NonInteractiveTimeout default = %v, want 5s", got)
	}
}

func TestNonInteractiveTimeout_EnvOverride(t *testing.T) {
	t.Setenv("SCOUT_EXEC_AUTH_NONINTERACTIVE_TIMEOUT_SECONDS", "2")
	if got := NonInteractiveTimeout(); got != 2*time.Second {
		t.Fatalf("NonInteractiveTimeout override = %v, want 2s", got)
	}
}

func TestKillGrace_Default(t *testing.T) {
	if got := KillGrace(); got != 5*time.Second {
		t.Fatalf("KillGrace default = %v, want 5s", got)
	}
}

func TestKillGrace_EnvOverride(t *testing.T) {
	t.Setenv("SCOUT_EXEC_AUTH_KILL_GRACE_SECONDS", "9")
	if got := KillGrace(); got != 9*time.Second {
		t.Fatalf("KillGrace override = %v, want 9s", got)
	}
}

// TestGetEnvInt_InvalidValueFallsBackToDefault covers the getEnvInt branch where
// the ENV var is SET but not a parseable int → the default is returned (a typo
// in an operator override must not crash or silently zero the timeout).
func TestGetEnvInt_InvalidValueFallsBackToDefault(t *testing.T) {
	t.Setenv("SCOUT_EXEC_AUTH_KILL_GRACE_SECONDS", "not-a-number")
	if got := KillGrace(); got != 5*time.Second {
		t.Fatalf("KillGrace with an unparseable ENV must fall back to the 5s default, got %v", got)
	}
}

// --- reaper knobs -------------------------------------
// AUGMENT: the contract baseline exercises the reaper end-to-end but never asserts
// the SCOUT_EXEC_REAPER_{INTERVAL,THRESHOLD}_SECONDS accessors directly. These pin
// the documented defaults (24h interval / 4h threshold floor) + ENV override + the
// unparseable-fallback branch so a typo can never silently zero the interval (a
// zeroed time.NewTicker panics) or drop the threshold below the 300s InteractiveTimeout
// ceiling.

func TestReaperInterval_Default(t *testing.T) {
	// Documented default: 86400s (24h daily scan).
	if got := ReaperInterval(); got != 86400*time.Second {
		t.Fatalf("ReaperInterval default = %v, want 24h (86400s)", got)
	}
}

func TestReaperInterval_EnvOverride(t *testing.T) {
	t.Setenv("SCOUT_EXEC_REAPER_INTERVAL_SECONDS", "120")
	if got := ReaperInterval(); got != 120*time.Second {
		t.Fatalf("ReaperInterval override = %v, want 120s", got)
	}
}

func TestReaperInterval_InvalidFallsBackToDefault(t *testing.T) {
	// A typo must not zero the interval — a 0 time.NewTicker panics in Start().
	t.Setenv("SCOUT_EXEC_REAPER_INTERVAL_SECONDS", "soon")
	if got := ReaperInterval(); got != 86400*time.Second {
		t.Fatalf("ReaperInterval with an unparseable ENV must fall back to the 24h default, got %v", got)
	}
}

func TestReaperThreshold_Default(t *testing.T) {
	// Documented floor: 14400s (4h) — MUST safely exceed InteractiveTimeout (300s).
	if got := ReaperThreshold(); got != 14400*time.Second {
		t.Fatalf("ReaperThreshold default = %v, want 4h (14400s)", got)
	}
	if ReaperThreshold() <= InteractiveTimeout() {
		t.Fatalf("ReaperThreshold (%v) MUST exceed InteractiveTimeout (%v) — floor",
			ReaperThreshold(), InteractiveTimeout())
	}
}

func TestReaperThreshold_EnvOverride(t *testing.T) {
	t.Setenv("SCOUT_EXEC_REAPER_THRESHOLD_SECONDS", "600")
	if got := ReaperThreshold(); got != 600*time.Second {
		t.Fatalf("ReaperThreshold override = %v, want 600s", got)
	}
}

func TestReaperThreshold_InvalidFallsBackToDefault(t *testing.T) {
	t.Setenv("SCOUT_EXEC_REAPER_THRESHOLD_SECONDS", "")
	// Empty string is treated as unset → default (getEnvInt only parses non-empty).
	if got := ReaperThreshold(); got != 14400*time.Second {
		t.Fatalf("ReaperThreshold with an empty ENV must fall back to the 4h default, got %v", got)
	}
}

// --- cooldown-TTL knob --------------------------------------------
// AUGMENT: the accessor itself had zero coverage. Its CONSUMER (cooldownTTLForClass,
// package kubernetes) is well covered, which is precisely how a knob accessor gets
// missed — the consumer's tests set the ENV and read the consumer, so a wrong default
// or a misspelled variable name inside CooldownTTL() shows up nowhere. These pin the
// accessor's own contract: the documented 60s default, the ENV override, the typo
// fallback, and the fact that a non-positive value is passed through UNCHANGED rather
// than normalized — 0 means "restore the FOREVER gate", and the >= budget
// clamp that could otherwise swallow it lives in the consumer, not here.

func TestCooldownTTL_Default(t *testing.T) {
	// Documented default: 60s, derived from ClusterManager.ValidationInterval — there is
	// no consumer for a re-opened gate until the next validation pass runs.
	if got := CooldownTTL(); got != 60*time.Second {
		t.Fatalf("CooldownTTL default = %v, want 60s", got)
	}
}

func TestCooldownTTL_EnvOverride(t *testing.T) {
	t.Setenv("SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS", "180")
	if got := CooldownTTL(); got != 180*time.Second {
		t.Fatalf("CooldownTTL override = %v, want 180s", got)
	}
}

func TestCooldownTTL_InvalidFallsBackToDefault(t *testing.T) {
	// A typo must degrade toward the documented default, not toward 0: a silent 0 would
	// switch the whole TTL relaxation off with no log and no error.
	t.Setenv("SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS", "1m")
	if got := CooldownTTL(); got != 60*time.Second {
		t.Fatalf("CooldownTTL with an unparseable ENV must fall back to the 60s default, got %v", got)
	}
}

func TestCooldownTTL_NonPositiveIsPassedThrough(t *testing.T) {
	// 0 and negative are the documented "disabled" values — markLaunchCooldown reads
	// ttl <= 0 as the FOREVER sentinel, which is the old behavior. The accessor
	// must not normalize them away, or an operator who switched the feature off would
	// silently get it back.
	t.Setenv("SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS", "0")
	if got := CooldownTTL(); got != 0 {
		t.Fatalf("CooldownTTL with knob=0 = %v, want 0 (the FOREVER gate)", got)
	}
	t.Setenv("SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS", "-5")
	if got := CooldownTTL(); got != -5*time.Second {
		t.Fatalf("CooldownTTL with knob=-5 = %v, want -5s (still <= 0 = the FOREVER gate)", got)
	}
}

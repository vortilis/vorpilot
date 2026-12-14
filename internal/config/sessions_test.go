// Package config — sessions_test.go
//
// Unit tests for SessionsConfig (TTL reaper).
package config

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// TestSessionsConfig_Defaults verifies DefaultLifecycleConfig sets the
// reaper defaults.
func TestSessionsConfig_Defaults(t *testing.T) {
	c := DefaultLifecycleConfig()
	if got := c.Sessions.ExecIdleTTL; got != 30*time.Minute {
		t.Errorf("ExecIdleTTL = %v, want 30m", got)
	}
	if got := c.Sessions.PfIdleTTL; got != 8*time.Hour {
		t.Errorf("PfIdleTTL = %v, want 8h", got)
	}
	if !c.Sessions.PfAutoCloseEnabled {
		t.Error("PfAutoCloseEnabled should default to true")
	}
	if got := c.Sessions.PfHealthGraceProbes; got != 3 {
		t.Errorf("PfHealthGraceProbes = %d, want 3", got)
	}
	if got := c.Sessions.ReaperInterval; got != 1*time.Minute {
		t.Errorf("ReaperInterval = %v, want 1m", got)
	}
	if got := c.Sessions.ReapDrainDelay; got != 500*time.Millisecond {
		t.Errorf("ReapDrainDelay = %v, want 500ms", got)
	}
}

// TestSessionsConfig_Validate_NegativeReapDrainDelay verifies that a negative
// ReapDrainDelay is rejected by Validate.
func TestSessionsConfig_Validate_NegativeReapDrainDelay(t *testing.T) {
	c := SessionsConfig{
		ReaperInterval: time.Minute,
		ReapDrainDelay: -1 * time.Millisecond,
	}
	if err := c.Validate(); err == nil {
		t.Fatal("expected Validate to reject negative ReapDrainDelay")
	}
}

// TestSessionsConfig_Validate_ZeroReapDrainDelayAllowed verifies =0 passes
// Validate (means "disable drain, abrupt close").
func TestSessionsConfig_Validate_ZeroReapDrainDelayAllowed(t *testing.T) {
	c := SessionsConfig{
		ReaperInterval: time.Minute,
		ReapDrainDelay: 0,
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("expected Validate to pass with ReapDrainDelay=0, got %v", err)
	}
}

// TestSessionsConfig_LoadFromEnv_ReapDrainDelay verifies an explicit value
// overrides the default.
func TestSessionsConfig_LoadFromEnv_ReapDrainDelay(t *testing.T) {
	t.Setenv("SCOUT_SESSION_REAP_DRAIN_DELAY", "250ms")
	c := LoadLifecycleConfigFromEnv()
	if c.Sessions.ReapDrainDelay != 250*time.Millisecond {
		t.Errorf("ReapDrainDelay = %v, want 250ms", c.Sessions.ReapDrainDelay)
	}
}

// TestSessionsConfig_LoadFromEnv_ReapDrainDelay_Zero verifies explicit =0
// honors the "disable drain" sentinel (consistent with sibling TTL vars).
func TestSessionsConfig_LoadFromEnv_ReapDrainDelay_Zero(t *testing.T) {
	t.Setenv("SCOUT_SESSION_REAP_DRAIN_DELAY", "0")
	c := LoadLifecycleConfigFromEnv()
	if c.Sessions.ReapDrainDelay != 0 {
		t.Errorf("ReapDrainDelay = %v, want 0 (disabled)", c.Sessions.ReapDrainDelay)
	}
}

// TestSessionsConfig_LoadFromEnv_ReapDrainDelay_Unset verifies empty ENV
// preserves the 500ms default.
func TestSessionsConfig_LoadFromEnv_ReapDrainDelay_Unset(t *testing.T) {
	// No t.Setenv — ensure the var is unset.
	c := LoadLifecycleConfigFromEnv()
	if c.Sessions.ReapDrainDelay != 500*time.Millisecond {
		t.Errorf("empty ENV: ReapDrainDelay = %v, want 500ms default",
			c.Sessions.ReapDrainDelay)
	}
}

// TestSessionsConfig_Validate_NegativeTTL verifies negative durations reject.
func TestSessionsConfig_Validate_NegativeTTL(t *testing.T) {
	cases := []SessionsConfig{
		{ExecIdleTTL: -1, ReaperInterval: time.Minute},
		{PfIdleTTL: -1, ReaperInterval: time.Minute},
		{PfHealthGraceProbes: -1, ReaperInterval: time.Minute},
	}
	for i, c := range cases {
		if err := c.Validate(); err == nil {
			t.Errorf("case %d: expected error, got nil (cfg=%+v)", i, c)
		}
	}
}

// TestSessionsConfig_Validate_ZeroReaperInterval verifies ReaperInterval=0 is rejected.
func TestSessionsConfig_Validate_ZeroReaperInterval(t *testing.T) {
	c := SessionsConfig{ReaperInterval: 0}
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for ReaperInterval=0, got nil")
	}
}

// TestSessionsConfig_Validate_ZeroTTLsAllowed verifies =0 TTLs pass Validate
// (they mean "disable reaping" for that session type).
func TestSessionsConfig_Validate_ZeroTTLsAllowed(t *testing.T) {
	c := SessionsConfig{
		ExecIdleTTL:         0,
		PfIdleTTL:           0,
		PfHealthGraceProbes: 0,
		ReaperInterval:      time.Minute,
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("expected Validate to pass with zero TTLs, got %v", err)
	}
}

// TestSessionsConfig_ShutdownTimeout covers SCOUT_SESSION_SHUTDOWN_TIMEOUT:
// the 10s default, the env value, the 1s–5m bounds, and zero as
// "keep the default" for a config built in code.
func TestSessionsConfig_ShutdownTimeout(t *testing.T) {
	if got := LoadLifecycleConfigFromEnv().Sessions.ShutdownTimeout; got != 10*time.Second {
		t.Fatalf("default ShutdownTimeout = %v, want 10s", got)
	}
	t.Setenv("SCOUT_SESSION_SHUTDOWN_TIMEOUT", "30s")
	if got := LoadLifecycleConfigFromEnv().Sessions.ShutdownTimeout; got != 30*time.Second {
		t.Fatalf("ShutdownTimeout from env = %v, want 30s", got)
	}
	for _, timeout := range []time.Duration{0, time.Second, 5 * time.Minute} {
		c := SessionsConfig{ReaperInterval: time.Minute, ShutdownTimeout: timeout}
		if err := c.Validate(); err != nil {
			t.Fatalf("ShutdownTimeout %v refused: %v", timeout, err)
		}
	}
	for _, timeout := range []time.Duration{-time.Second, 999 * time.Millisecond, 5*time.Minute + time.Second} {
		c := SessionsConfig{ReaperInterval: time.Minute, ShutdownTimeout: timeout}
		if err := c.Validate(); err == nil {
			t.Fatalf("ShutdownTimeout %v accepted", timeout)
		}
	}
}

// TestSessionsConfig_ExecCloseGrace covers SCOUT_SESSION_EXEC_CLOSE_GRACE: the
// 2s default, the env value, zero as "cut at once", and the 0–3s bounds.
func TestSessionsConfig_ExecCloseGrace(t *testing.T) {
	if got := LoadLifecycleConfigFromEnv().Sessions.ExecCloseGrace; got != 2*time.Second {
		t.Fatalf("default ExecCloseGrace = %v, want 2s", got)
	}
	t.Setenv("SCOUT_SESSION_EXEC_CLOSE_GRACE", "0")
	if got := LoadLifecycleConfigFromEnv().Sessions.ExecCloseGrace; got != 0 {
		t.Fatalf("ExecCloseGrace from env = %v, want 0 (cut at once)", got)
	}
	t.Setenv("SCOUT_SESSION_EXEC_CLOSE_GRACE", "500ms")
	if got := LoadLifecycleConfigFromEnv().Sessions.ExecCloseGrace; got != 500*time.Millisecond {
		t.Fatalf("ExecCloseGrace from env = %v, want 500ms", got)
	}
	for _, grace := range []time.Duration{0, 2 * time.Second, 3 * time.Second} {
		c := SessionsConfig{ReaperInterval: time.Minute, ExecCloseGrace: grace}
		if err := c.Validate(); err != nil {
			t.Fatalf("ExecCloseGrace %v refused: %v", grace, err)
		}
	}
	for _, grace := range []time.Duration{-time.Second, 3*time.Second + time.Millisecond, 5 * time.Second} {
		c := SessionsConfig{ReaperInterval: time.Minute, ExecCloseGrace: grace}
		if err := c.Validate(); err == nil {
			t.Fatalf("ExecCloseGrace %v accepted", grace)
		}
	}
}

// TestSessionsConfig_LoadFromEnv_AllVars verifies all 5 ENV vars are honored.
func TestSessionsConfig_LoadFromEnv_AllVars(t *testing.T) {
	t.Setenv("SCOUT_SESSION_EXEC_IDLE_TTL", "15m")
	t.Setenv("SCOUT_SESSION_PF_IDLE_TTL", "4h")
	t.Setenv("SCOUT_SESSION_PF_AUTOCLOSE_ENABLED", "false")
	t.Setenv("SCOUT_SESSION_PF_HEALTH_GRACE_PROBES", "5")
	t.Setenv("SCOUT_SESSION_REAPER_INTERVAL", "45s")

	c := LoadLifecycleConfigFromEnv()

	if c.Sessions.ExecIdleTTL != 15*time.Minute {
		t.Errorf("ExecIdleTTL = %v, want 15m", c.Sessions.ExecIdleTTL)
	}
	if c.Sessions.PfIdleTTL != 4*time.Hour {
		t.Errorf("PfIdleTTL = %v, want 4h", c.Sessions.PfIdleTTL)
	}
	if c.Sessions.PfAutoCloseEnabled {
		t.Error("PfAutoCloseEnabled = true, want false")
	}
	if c.Sessions.PfHealthGraceProbes != 5 {
		t.Errorf("PfHealthGraceProbes = %d, want 5", c.Sessions.PfHealthGraceProbes)
	}
	if c.Sessions.ReaperInterval != 45*time.Second {
		t.Errorf("ReaperInterval = %v, want 45s", c.Sessions.ReaperInterval)
	}
}

// TestSessionsConfig_LoadFromEnv_ExecTTLZeroDisables verifies explicit =0
// disables exec reaping (and does not fall back to 30m default).
func TestSessionsConfig_LoadFromEnv_ExecTTLZeroDisables(t *testing.T) {
	t.Setenv("SCOUT_SESSION_EXEC_IDLE_TTL", "0")

	c := LoadLifecycleConfigFromEnv()
	if c.Sessions.ExecIdleTTL != 0 {
		t.Errorf("ExecIdleTTL = %v, want 0 (disabled)", c.Sessions.ExecIdleTTL)
	}
}

// TestSessionsConfig_LoadFromEnv_PfTTLZeroDisables verifies explicit =0
// disables PF reaping.
func TestSessionsConfig_LoadFromEnv_PfTTLZeroDisables(t *testing.T) {
	t.Setenv("SCOUT_SESSION_PF_IDLE_TTL", "0")

	c := LoadLifecycleConfigFromEnv()
	if c.Sessions.PfIdleTTL != 0 {
		t.Errorf("PfIdleTTL = %v, want 0 (disabled)", c.Sessions.PfIdleTTL)
	}
}

// TestSessionsConfig_LoadFromEnv_InvalidDuration verifies parse failure
// falls back to the default.
func TestSessionsConfig_LoadFromEnv_InvalidDuration(t *testing.T) {
	t.Setenv("SCOUT_SESSION_EXEC_IDLE_TTL", "not-a-duration")

	c := LoadLifecycleConfigFromEnv()
	// Parse error → sentinel -1 returned by getEnvDuration → skipped → default stays.
	if c.Sessions.ExecIdleTTL != 30*time.Minute {
		t.Errorf("expected default 30m on parse error, got %v", c.Sessions.ExecIdleTTL)
	}
}

// TestLifecycleConfig_Validate_RejectsInvalidSessions verifies that the
// top-level LifecycleConfig.Validate() actually invokes SessionsConfig.Validate()
// (the wire call in enricher_config.go).
func TestLifecycleConfig_Validate_RejectsInvalidSessions(t *testing.T) {
	c := DefaultLifecycleConfig()
	c.Sessions.ReaperInterval = 0 // invalid

	err := c.Validate()
	if err == nil {
		t.Fatal("expected Validate to reject ReaperInterval=0, got nil")
	}
	if !strings.Contains(err.Error(), "invalid SessionsConfig") {
		t.Errorf("expected error to wrap 'invalid SessionsConfig', got: %v", err)
	}
	// Defensive: make sure we're returning a real error, not errors.Is panic.
	if errors.Is(err, nil) {
		t.Fatal("err should not be nil")
	}
}

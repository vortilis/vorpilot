// config_test.go contains unit tests for top-level Config Load() and
// accessor methods (Address, ...). Subsystem configs (Lifecycle, BuffConn,
// etc.) and the licensing switch have their own *_test.go files.
package config

import (
	"os"
	"testing"
)

func TestLoad_BuffConnIntegration(t *testing.T) {
	// Test that BuffConn config is loaded with default values
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	// Verify BuffConn is loaded with default buffer size
	expectedSize := 10 * 1024 * 1024 // 10MB
	if cfg.BuffConn.BufferSize != expectedSize {
		t.Errorf("BuffConn.BufferSize = %d, want %d", cfg.BuffConn.BufferSize, expectedSize)
	}
}

func TestLoad_BuffConnWithEnv(t *testing.T) {
	// Set custom buffer size via ENV
	customSize := "5242880" // 5MB
	_ = os.Setenv("SCOUT_BUFFCONN_BUFFER_SIZE", customSize)
	defer func() { _ = os.Unsetenv("SCOUT_BUFFCONN_BUFFER_SIZE") }()

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	// Verify custom buffer size is loaded
	expectedSize := 5242880
	if cfg.BuffConn.BufferSize != expectedSize {
		t.Errorf("BuffConn.BufferSize = %d, want %d", cfg.BuffConn.BufferSize, expectedSize)
	}
}

func TestLoad_ConfigRoundtrip(t *testing.T) {
	// Test config roundtrip: load → use → verify all fields present

	// Set various ENV variables
	_ = os.Setenv("SCOUT_BUFFCONN_BUFFER_SIZE", "20971520") // 20MB
	defer func() { _ = os.Unsetenv("SCOUT_BUFFCONN_BUFFER_SIZE") }()

	// Load config
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}

	// Verify all major config sections are present
	if cfg.Server.Port == 0 {
		t.Error("Server config not loaded")
	}
	if cfg.Logger.Level == "" {
		t.Error("Logger config not loaded")
	}
	if cfg.Debug.Port == 0 {
		t.Error("Debug config not loaded")
	}
	if cfg.Metrics.Namespace == "" {
		t.Error("Metrics config not loaded")
	}
	if cfg.Lifecycle.InformerPool.TTL == 0 {
		t.Error("Lifecycle config not loaded")
	}
	if cfg.BuffConn.BufferSize == 0 {
		t.Error("BuffConn config not loaded")
	}

	// Verify BuffConn has expected custom value
	if cfg.BuffConn.BufferSize != 20971520 {
		t.Errorf("BuffConn.BufferSize = %d, want 20971520", cfg.BuffConn.BufferSize)
	}
}

// TestDeferExecAuthProbeEnabled verifies the runtime decision matrix:
// embedded vs standalone × env-set vs env-unset, plus invalid-env fallback
// and nil receiver.
//
// Env-isolation: each sub-test picks exactly one branch (set OR unset) —
// NO t.Setenv("X","") + os.Unsetenv mix (those primitives compose badly).
func TestDeferExecAuthProbeEnabled(t *testing.T) {
	// unset env once at test start so leakage from prior tests does not
	// contaminate the unset-env sub-cases.
	_ = os.Unsetenv("SCOUT_DEFER_EXEC_AUTH_PROBE")
	t.Cleanup(func() { _ = os.Unsetenv("SCOUT_DEFER_EXEC_AUTH_PROBE") })

	cases := []struct {
		name     string
		embedded bool
		setEnv   bool // if true, t.Setenv with env; if false, ensure unset
		env      string
		want     bool
	}{
		{"embedded, no env", true, false, "", true},
		{"embedded, env=false", true, true, "false", false},
		{"standalone, no env", false, false, "", false},
		{"standalone, env=true", false, true, "true", true},
		{"embedded, invalid env → default", true, true, "notabool", true},
		{"standalone, invalid env → default", false, true, "garbage", false},
		{"standalone, env=1", false, true, "1", true},
		{"embedded, env=0", true, true, "0", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setEnv {
				t.Setenv("SCOUT_DEFER_EXEC_AUTH_PROBE", tc.env)
			} else {
				_ = os.Unsetenv("SCOUT_DEFER_EXEC_AUTH_PROBE")
			}
			c := &Config{Embedded: tc.embedded}
			if got := c.DeferExecAuthProbeEnabled(); got != tc.want {
				t.Fatalf("want %v, got %v", tc.want, got)
			}
		})
	}
}

// TestDeferExecAuthProbeEnabled_NilReceiver verifies nil-safety
// (callers may invoke before Config is loaded — same pattern as IsCE).
func TestDeferExecAuthProbeEnabled_NilReceiver(t *testing.T) {
	var c *Config
	if c.DeferExecAuthProbeEnabled() != false {
		t.Fatal("nil receiver must return false")
	}
}

// TestLoad_SCOUT_CEIsIgnored: SCOUT_CE is gone — Server CE is the
// free core's own build, not a flag. An old chart that still sets it changes
// nothing in the loaded config: licensing stays what SCOUT_LICENSING_REQUIRED says.
func TestLoad_SCOUT_CEIsIgnored(t *testing.T) {
	for _, licensing := range []string{"true", "false"} {
		t.Run("licensing="+licensing, func(t *testing.T) {
			t.Setenv("SCOUT_CE", "true")
			t.Setenv("SCOUT_LICENSING_REQUIRED", licensing)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() failed: %v", err)
			}
			if got := cfg.LicensingRequired; got != (licensing == "true") {
				t.Fatalf("LicensingRequired = %v with SCOUT_CE=true, want %s", got, licensing)
			}
		})
	}
}

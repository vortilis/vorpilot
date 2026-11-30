// process_role_test.go verifies SCOUT_PROCESS_ROLE: any role name loads (the
// App decides whether this build runs it), a malformed one fails Load, and an
// unset one is the default role.
package config

import (
	"strings"
	"testing"
)

func TestLoad_ProcessRole(t *testing.T) {
	t.Setenv("SCOUT_PROCESS_ROLE", "some-extension-role")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.ProcessRole != "some-extension-role" || cfg.IsMainRole() {
		t.Fatalf("ProcessRole = %q, main = %v", cfg.ProcessRole, cfg.IsMainRole())
	}
}

func TestLoad_DefaultProcessRole(t *testing.T) {
	t.Setenv("SCOUT_PROCESS_ROLE", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.ProcessRole != ProcessRoleDefault || !cfg.IsMainRole() {
		t.Fatalf("ProcessRole = %q, want %q", cfg.ProcessRole, ProcessRoleDefault)
	}
}

func TestLoad_RejectsMalformedProcessRole(t *testing.T) {
	t.Setenv("SCOUT_PROCESS_ROLE", "Worker 1")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SCOUT_PROCESS_ROLE") {
		t.Fatalf("Load() error = %v, want SCOUT_PROCESS_ROLE error", err)
	}
}

func TestProcessRole_Validate(t *testing.T) {
	for _, role := range []ProcessRole{ProcessRoleDefault, "some-extension-role", "extension-process"} {
		if err := role.Validate(); err != nil {
			t.Errorf("%q: %v", role, err)
		}
	}
	for _, role := range []ProcessRole{"", "-x", "x-", "Default", "a b", "a_b"} {
		if err := role.Validate(); err == nil {
			t.Errorf("%q validated", role)
		}
	}
}

func TestIsMainRole(t *testing.T) {
	cases := map[ProcessRole]bool{
		"":                         true,
		ProcessRoleDefault:         true,
		ProcessRole("extension-x"): false,
	}
	for role, want := range cases {
		if got := (&Config{ProcessRole: role}).IsMainRole(); got != want {
			t.Errorf("%q: main = %v, want %v", role, got, want)
		}
	}
	var nilConfig *Config
	if nilConfig.IsMainRole() {
		t.Error("nil config reports the main role")
	}
}

// system_test.go contains unit tests for SystemService handlers.
package service

import (
	"context"
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/version"
	"vortilis.com/vorpilot/pkg/logger"
)

func newTestLogger(t *testing.T) *logger.Logger {
	t.Helper()
	log, err := logger.New(&logger.Config{
		Level:  "DEBUG",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("failed to create test logger: %v", err)
	}
	return log
}

// TestGetVersion_ReportsTheGoVersionTheBuildSet verifies GetVersion answers
// with the Go version the build set, not the runtime's (which an obfuscating
// build reports as "unknown").
func TestGetVersion_ReportsTheGoVersionTheBuildSet(t *testing.T) {
	previous := version.GoVersion
	version.GoVersion = "go1.99.1"
	t.Cleanup(func() { version.GoVersion = previous })

	resp, err := NewSystemService(newTestLogger(t), nil).GetVersion(context.Background(), &pbv1.GetVersionRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.GoVersion != "go1.99.1" {
		t.Errorf("GoVersion: expected the build's go1.99.1, got %q", resp.GoVersion)
	}
}

// TestGetConfig_ReturnsExposedMap verifies GetConfig returns the pre-computed map.
func TestGetConfig_ReturnsExposedMap(t *testing.T) {
	log := newTestLogger(t)
	configMap := map[string]string{
		"SCOUT_FIELD_MANAGER": "my-manager",
		"SCOUT_TIMEOUT":       "30s",
	}
	svc := NewSystemService(log, configMap)

	resp, err := svc.GetConfig(context.Background(), &pbv1.GetConfigRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Config) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(resp.Config))
	}
	if resp.Config["SCOUT_FIELD_MANAGER"] != "my-manager" {
		t.Errorf("SCOUT_FIELD_MANAGER: expected 'my-manager', got %q", resp.Config["SCOUT_FIELD_MANAGER"])
	}
	if resp.Config["SCOUT_TIMEOUT"] != "30s" {
		t.Errorf("SCOUT_TIMEOUT: expected '30s', got %q", resp.Config["SCOUT_TIMEOUT"])
	}
}

// TestGetConfig_EmptyMap verifies GetConfig with empty map returns empty response.
func TestGetConfig_EmptyMap(t *testing.T) {
	log := newTestLogger(t)
	svc := NewSystemService(log, map[string]string{})

	resp, err := svc.GetConfig(context.Background(), &pbv1.GetConfigRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Config == nil {
		t.Fatal("expected non-nil config map in response")
	}
	if len(resp.Config) != 0 {
		t.Errorf("expected empty config map, got %d entries", len(resp.Config))
	}
}

// TestGetConfig_NilMap verifies GetConfig with nil map does not panic.
func TestGetConfig_NilMap(t *testing.T) {
	log := newTestLogger(t)
	svc := NewSystemService(log, nil)

	resp, err := svc.GetConfig(context.Background(), &pbv1.GetConfigRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
}

// TestExposeConfig_AddsKeysButNeverOverridesTheCore: an extension
// adds the keys of the settings it loads itself; a key already exposed — the
// core's own, or one added before — is refused and keeps its value.
func TestExposeConfig_AddsKeysButNeverOverridesTheCore(t *testing.T) {
	svc := NewSystemService(newTestLogger(t), map[string]string{"SCOUT_FIELD_MANAGER": "core"})
	if err := svc.ExposeConfig("SCOUT_EXTENSION_ENABLED", "true"); err != nil {
		t.Fatal(err)
	}
	if err := svc.ExposeConfig("SCOUT_FIELD_MANAGER", "extension"); err == nil {
		t.Fatal("a core key was overridden")
	}
	if err := svc.ExposeConfig("SCOUT_EXTENSION_ENABLED", "false"); err == nil {
		t.Fatal("a key was exposed twice")
	}
	if err := svc.ExposeConfig("", "x"); err == nil {
		t.Fatal("an empty key was accepted")
	}
	resp, err := svc.GetConfig(context.Background(), &pbv1.GetConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Config["SCOUT_FIELD_MANAGER"] != "core" || resp.Config["SCOUT_EXTENSION_ENABLED"] != "true" {
		t.Fatalf("config = %v", resp.Config)
	}

	empty := NewSystemService(newTestLogger(t), nil)
	if err := empty.ExposeConfig("SCOUT_EXTENSION_ENABLED", "true"); err != nil {
		t.Fatalf("a service without core keys refused: %v", err)
	}
}

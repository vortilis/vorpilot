// Package config - lifecycle_defaults_test.go
//
// Unit tests for defaultUploadTempDir() and the SCOUT_UPLOAD_TEMP_DIR override
// precedence (per-user upload temp dir on shared hosts).
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestDefaultUploadTempDir_SuffixMatchesLiveUid asserts that on Unix the default
// upload temp dir ends with "scout-uploads-<live-uid>", giving each OS user a
// private base and eliminating the cross-user 0700 collision.
func TestDefaultUploadTempDir_SuffixMatchesLiveUid(t *testing.T) {
	uid := os.Getuid()
	if uid < 0 {
		t.Skip("os.Getuid() < 0 (Windows): no uid suffix on this platform")
	}

	got := defaultUploadTempDir()
	wantSuffix := fmt.Sprintf("scout-uploads-%d", uid)
	if filepath.Base(got) != wantSuffix {
		t.Errorf("defaultUploadTempDir() = %q, want base %q (suffix == live uid)", got, wantSuffix)
	}
}

// TestDefaultUploadTempDir_RootedAtOSTempDir asserts the default is rooted at
// os.TempDir() (not a hardcoded /tmp), so macOS $TMPDIR and Windows %TEMP% are
// honoured.
func TestDefaultUploadTempDir_RootedAtOSTempDir(t *testing.T) {
	got := defaultUploadTempDir()
	// defaultUploadTempDir joins via filepath.Join, which cleans any trailing
	// separator; os.TempDir() may carry one ($TMPDIR on macOS ends in "/"), so
	// compare against the cleaned root, not the raw value.
	want := filepath.Clean(os.TempDir())
	if dir := filepath.Dir(got); dir != want {
		t.Errorf("filepath.Dir(defaultUploadTempDir()) = %q, want clean os.TempDir() = %q", dir, want)
	}
}

// TestDefaultUploadTempDir_DeterministicForLiveUid asserts the default is a pure
// function of the live uid: repeated calls within one process return the same
// path. This guarantees the manager and any later resolver agree on one base.
func TestDefaultUploadTempDir_DeterministicForLiveUid(t *testing.T) {
	first := defaultUploadTempDir()
	for i := 0; i < 3; i++ {
		if got := defaultUploadTempDir(); got != first {
			t.Errorf("defaultUploadTempDir() call %d = %q, want stable %q", i+1, got, first)
		}
	}
}

// TestDefaultUploadTempDir_NoBareScoutUploadsOnUnix asserts that on Unix the
// default never resolves to the old shared base "scout-uploads" (no uid suffix) —
// that bare path is the cross-user 0700 collision this fix removes.
func TestDefaultUploadTempDir_NoBareScoutUploadsOnUnix(t *testing.T) {
	if os.Getuid() < 0 {
		t.Skip("os.Getuid() < 0 (Windows): bare scout-uploads is the expected base")
	}

	if base := filepath.Base(defaultUploadTempDir()); base == "scout-uploads" {
		t.Errorf("defaultUploadTempDir() base = %q, must be uid-suffixed on Unix (old shared collision path)", base)
	}
}

// TestLoadLifecycleConfigFromEnv_UploadTempDirOverrideWins asserts the
// SCOUT_UPLOAD_TEMP_DIR override is applied after the (new per-user) default and
// wins, so operators who set it are unaffected by this change.
func TestLoadLifecycleConfigFromEnv_UploadTempDirOverrideWins(t *testing.T) {
	t.Setenv("SCOUT_UPLOAD_TEMP_DIR", "/custom")

	config := LoadLifecycleConfigFromEnv()
	if config.Upload.TempDir != "/custom" {
		t.Errorf("config.Upload.TempDir = %q, want %q (env override must win over default)", config.Upload.TempDir, "/custom")
	}
}

// TestLoadLifecycleConfigFromEnv_UploadTempDirDefaultsWhenUnset asserts the
// false-branch of the override: when SCOUT_UPLOAD_TEMP_DIR is empty the per-user
// default from defaultUploadTempDir() flows through unchanged, so the new default
// is what production actually gets.
func TestLoadLifecycleConfigFromEnv_UploadTempDirDefaultsWhenUnset(t *testing.T) {
	t.Setenv("SCOUT_UPLOAD_TEMP_DIR", "")

	config := LoadLifecycleConfigFromEnv()
	if want := defaultUploadTempDir(); config.Upload.TempDir != want {
		t.Errorf("config.Upload.TempDir = %q, want default %q (no env → per-user default)", config.Upload.TempDir, want)
	}
}

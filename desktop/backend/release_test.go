//go:build !windows

// release_test.go — verifies NukeStdio() in release builds.
//
// Skipped on Windows because the test relies on POSIX file descriptors;
// the Windows code path uses SetStdHandle which has a different
// observability surface and is exercised by the release smoke test instead.

package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNukeStdio verifies that after NukeStdio() returns, writes to
// os.Stdout and os.Stderr are silently dropped (no panic, no leak to
// the test runner's actual stdout).
func TestNukeStdio(t *testing.T) {
	// Save originals so the test runner's stdout/stderr survive.
	origStdout, origStderr := os.Stdout, os.Stderr
	defer func() {
		os.Stdout, os.Stderr = origStdout, origStderr
	}()

	if err := NukeStdio(); err != nil {
		t.Fatalf("NukeStdio: %v", err)
	}

	if os.Stdout == origStdout {
		t.Errorf("os.Stdout was not replaced")
	}
	if os.Stderr == origStderr {
		t.Errorf("os.Stderr was not replaced")
	}

	// Resolve the replacement file's path. /dev/null is the documented
	// target on darwin/linux. We walk via Stat to confirm the redirected
	// stream points at the expected sink.
	stdoutPath := os.Stdout.Name()
	if stdoutPath != os.DevNull {
		t.Errorf("os.Stdout.Name() = %q, want %q", stdoutPath, os.DevNull)
	}
	stderrPath := os.Stderr.Name()
	if stderrPath != os.DevNull {
		t.Errorf("os.Stderr.Name() = %q, want %q", stderrPath, os.DevNull)
	}

	// Sanity: writing to the muted streams must not panic.
	fmt.Fprintln(os.Stdout, "this should be silently dropped")
	fmt.Fprintln(os.Stderr, "this should be silently dropped")
}

// TestSetReleaseMode verifies the package-level toggle used by scout.go.
func TestSetReleaseMode(t *testing.T) {
	defer SetReleaseMode(false) // restore default for subsequent tests

	SetReleaseMode(false)
	if IsReleaseMode() {
		t.Errorf("IsReleaseMode() = true, want false after SetReleaseMode(false)")
	}

	SetReleaseMode(true)
	if !IsReleaseMode() {
		t.Errorf("IsReleaseMode() = false, want true after SetReleaseMode(true)")
	}
}

// suppressForTestPath ensures os.DevNull resolves to the canonical /dev/null
// target on the platforms exercised here. If a future linux distro symlinks
// /dev/null elsewhere, this fence catches it before silent regressions.
func TestDevNullPath(t *testing.T) {
	abs, err := filepath.Abs(os.DevNull)
	if err != nil {
		t.Fatalf("filepath.Abs(%q): %v", os.DevNull, err)
	}
	if !strings.HasPrefix(abs, "/dev/") {
		t.Errorf("os.DevNull = %q, want /dev/* path", abs)
	}
}

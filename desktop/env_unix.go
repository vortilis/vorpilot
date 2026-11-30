//go:build darwin || linux

// env_unix.go initializes environment variables for Unix systems.
// On macOS/Linux, GUI apps launched from Finder/Desktop don't inherit
// the user's shell PATH. This causes issues with exec-based credential
// plugins like gke-gcloud-auth-plugin.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

func init() {
	initUserPath()
}

// initUserPath gets the user's PATH from their login shell and sets it
// for the current process. This ensures that tools like gke-gcloud-auth-plugin
// are found even when the app is launched from Finder/Spotlight.
//
// It runs in init(), before any logging exists, so there is nowhere to report
// a failure: a Setenv error leaves the inherited value, which is what the app
// would have without this function.
func initUserPath() {
	// Ensure HOME is set (might be missing when launched from Finder)
	home := os.Getenv("HOME")
	if home == "" {
		if u, err := user.Current(); err == nil {
			home = u.HomeDir
			_ = os.Setenv("HOME", home)
		}
	}

	// 1. The login shell; 2. the rc files sourced directly; 3. common paths.
	newPath := shellPath(loginShell(), home)
	if newPath == "" || newPath == os.Getenv("PATH") {
		if path := rcFilePath(home); path != "" {
			newPath = path
		}
	}
	if newPath == "" {
		newPath = buildFallbackPath(home)
	}
	_ = os.Setenv("PATH", newPath)
}

// loginShell is the user's shell, or the OS default when SHELL is unset.
func loginShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	if _, err := os.Stat("/bin/zsh"); err == nil {
		return "/bin/zsh" // macOS default since Catalina
	}
	return "/bin/bash" // Linux default
}

// shellPath asks the login shell for its PATH: interactive first (-i sources
// .zshrc/.bashrc, where tools like the gcloud SDK are configured; -l sources
// .zprofile/.bash_profile), then login only, since some .bashrc files exit early
// when not interactive. Empty when both fail.
func shellPath(shell, home string) string {
	for _, args := range [][]string{{"-l", "-i", "-c", "echo $PATH"}, {"-l", "-c", "echo $PATH"}} {
		cmd := exec.Command(shell, args...)
		cmd.Env = append(os.Environ(), "HOME="+home)
		if output, err := cmd.Output(); err == nil {
			return strings.TrimSpace(string(output))
		}
	}
	return ""
}

// rcFilePath sources ~/.zshrc or ~/.bashrc directly and returns the PATH it
// sets, when that differs from the current one. Empty otherwise.
func rcFilePath(home string) string {
	rcFiles := []struct{ shell, rc string }{
		{"/bin/zsh", filepath.Join(home, ".zshrc")},
		{"/bin/bash", filepath.Join(home, ".bashrc")},
	}
	for _, rc := range rcFiles {
		if !fileExists(rc.rc) || !fileExists(rc.shell) {
			continue
		}
		cmd := exec.Command(rc.shell, "-c", fmt.Sprintf("source %s 2>/dev/null; echo $PATH", rc.rc))
		cmd.Env = append(os.Environ(), "HOME="+home)
		output, err := cmd.Output()
		if err != nil {
			continue
		}
		if path := strings.TrimSpace(string(output)); path != "" && path != os.Getenv("PATH") {
			return path
		}
	}
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// buildFallbackPath constructs PATH from common locations
func buildFallbackPath(home string) string {
	paths := []string{
		// User-specific paths
		filepath.Join(home, "google-cloud-sdk", "bin"),      // Default GCloud SDK
		filepath.Join(home, "y", "google-cloud-sdk", "bin"), // Custom location (macOS)
		filepath.Join(home, ".local", "bin"),                // Python, pipx, etc.
		filepath.Join(home, "go", "bin"),                    // Go binaries
		filepath.Join(home, "bin"),                          // User bin
		// macOS paths
		"/opt/homebrew/bin", // Homebrew on Apple Silicon
		// Common paths
		"/usr/local/bin",
		"/usr/local/go/bin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
		// Linux snap
		"/snap/bin",
	}

	existing := []string{}
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			existing = append(existing, p)
		}
	}

	currentPath := os.Getenv("PATH")
	if currentPath != "" {
		existing = append(existing, currentPath)
	}

	return strings.Join(existing, ":")
}

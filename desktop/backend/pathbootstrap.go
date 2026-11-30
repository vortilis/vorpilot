// pathbootstrap.go — compensates for macOS GUI-launched apps receiving
// a minimal PATH that doesn't include Homebrew, user-level tool installs
// (~/.local/bin, ~/go/bin), or version-managed shims (asdf, mise, pyenv).
//
// When VorPilot is launched via Finder or Dock, macOS gives it only
// `/usr/bin:/bin:/usr/sbin:/sbin`. Any `exec.Command("kubectl", ...)` etc
// then fails unless kubectl happens to live in one of those dirs
// (it doesn't — Homebrew installs to `/opt/homebrew/bin` or
// `/usr/local/bin`, and users frequently add custom locations via their
// shell rc files).
//
// The fix is what VS Code, Docker Desktop, and GitHub Desktop all do:
// at startup, invoke the user's login shell (`zsh -l -c 'echo $PATH'`),
// parse the PATH it exports, merge into the Go process env. All
// subsequent `exec.Command(...)` calls then see the same tools the user
// sees in their terminal.
//
// Windows inherits user PATH through the registry (HKCU/HKLM) for GUI
// apps; no bootstrap needed. Linux GUI-launched apps (via .desktop files)
// may or may not inherit shell PATH depending on DE, but a shell-probe is
// still effective, so we run the bootstrap there too.
package backend

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// BootstrapPATH merges the user's login-shell PATH into the Go process
// environment. Returns nil on success or a non-fatal warning error — the
// caller logs and continues; a broken PATH bootstrap should not prevent
// the app from starting (LSEnvironment or the default PATH may still cover
// enough tools for some users).
//
// Idempotent: subsequent calls merge again, deduplicating entries.
func BootstrapPATH() error {
	if runtime.GOOS == "windows" {
		return nil
	}

	shell := os.Getenv("SHELL")
	if shell == "" {
		switch runtime.GOOS {
		case "darwin":
			shell = "/bin/zsh" // macOS default since Catalina (10.15)
		default:
			shell = "/bin/sh"
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// `-l` runs as login shell so .zprofile/.profile are sourced —
	// user PATH additions often live there (brew shellenv, asdf init).
	// `-c 'printf %s $PATH'` avoids trailing newline that `echo` adds.
	cmd := exec.CommandContext(ctx, shell, "-l", "-c", "printf %s \"$PATH\"")
	// Minimal env so user rc scripts don't surprise us with colored
	// prompts, `set -u` traps, etc. Keep HOME so ~/.zshrc works.
	cmd.Env = []string{
		"HOME=" + os.Getenv("HOME"),
		"USER=" + os.Getenv("USER"),
		"LOGNAME=" + os.Getenv("LOGNAME"),
		"TERM=dumb",
		"SHELL=" + shell,
	}

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("pathbootstrap: %s -l -c failed: %w", shell, err)
	}

	shellPath := strings.TrimSpace(string(out))
	if shellPath == "" {
		return fmt.Errorf("pathbootstrap: login shell returned empty PATH")
	}

	merged := mergePATHs(shellPath, os.Getenv("PATH"))
	if err := os.Setenv("PATH", merged); err != nil {
		return fmt.Errorf("pathbootstrap: os.Setenv PATH: %w", err)
	}

	log.Printf("pathbootstrap: PATH merged from %s (-l), %d entries", shell, strings.Count(merged, ":")+1)
	return nil
}

// mergePATHs prepends entries from first onto second, skipping duplicates
// and preserving order. Empty entries are dropped. The intent is "user's
// shell paths take priority over whatever macOS seeded us with, but the
// seeded entries remain as fallback".
func mergePATHs(first, second string) string {
	seen := make(map[string]bool)
	var merged []string
	for _, src := range []string{first, second} {
		for _, p := range strings.Split(src, ":") {
			p = strings.TrimSpace(p)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			merged = append(merged, p)
		}
	}
	return strings.Join(merged, ":")
}

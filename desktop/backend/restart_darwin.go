// restart_darwin.go — macOS helper for spawning the replacement
// process during RestartApp.
//
// On macOS, direct fork+exec of the in-bundle binary (what works fine
// on Linux) has a subtle failure mode: the child's NSApplicationMain
// registers with LaunchServices at some point during init, and
// LaunchServices + AppKit consider a process-of-the-same-bundle-id
// within the parent's scope as coordinated. When the parent calls
// `wailsRuntime.Quit` → `NSApplication terminate:`, the shutdown
// machinery cascades to the still-initializing child and kills it.
// User-visible: "new window appears, then both close simultaneously".
// Setsid does NOT help here — the relationship is at the AppKit /
// LaunchServices level, not session / process-group.
//
// Fix: go through `/usr/bin/open -n -a <bundle>`. The `-n` flag forces
// a brand-new NSApplication instance via LaunchServices, independent
// of the parent's app-lifecycle. `open` itself exits quickly after
// dispatching, so even if it's in the parent's process group, the
// actual NSApplication instance isn't.
//
// Fallback: when we can't find an enclosing .app bundle (dev build,
// running via `wails dev` or raw `go run`), we direct-exec. Setsid
// applies in either case; it does nothing harmful when we go through
// `open`, and gives us the usual detach for the raw-binary path.

//go:build darwin

package backend

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// newRestartCommand builds the command to spawn as replacement. When
// exe sits inside an .app bundle we use `open -n -a <bundle>`;
// otherwise we direct-exec with the original args.
func newRestartCommand(exe string, args []string) *exec.Cmd {
	if bundle := enclosingAppBundle(exe); bundle != "" {
		log.Printf("updater/restart: via LaunchServices (`open -n -a %s`)", bundle)
		// `open -a <path>` picks up the bundle by path (not by name)
		// so this works regardless of whether the bundle is registered
		// in /Applications or still sitting in ~/Applications or
		// ~/Downloads etc. `-n` forces a new instance; without it,
		// LaunchServices would activate the existing app (us, dying)
		// instead of spawning a fresh one.
		//
		// Note: we drop `args` here intentionally. `open` doesn't
		// forward extra arguments to the launched app by default
		// (would need `--args` separator), and nothing in VorPilot's
		// main() reads os.Args[1:] anyway — the dev builds rely on
		// env vars for their flags. If that ever changes, this needs
		// `append([]string{"-n", "-a", bundle, "--args"}, args...)`.
		_ = args
		return exec.Command("/usr/bin/open", "-n", "-a", bundle)
	}
	log.Printf("updater/restart: direct-exec (no enclosing .app bundle): %s", exe)
	return exec.Command(exe, args...)
}

// configureSpawnedProcess detaches the child into its own session
// (for the fallback direct-exec path; harmless on the `open -n` path
// since open itself exits quickly).
func configureSpawnedProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	// Propagate stdio so terminal-launched dev builds keep their log
	// trace. For `open -n`, stdio is meaningless (open doesn't forward
	// it to the launched app), but setting it is harmless.
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
}

// enclosingAppBundle walks up from exe's directory looking for a
// `.app` directory. Returns the bundle path when found, empty string
// when the binary is not inside any .app (dev-build scenarios).
//
// Expected layouts this matches:
//
//	/Applications/VorPilot.app/Contents/MacOS/vorpilot
//	~/Applications/VorPilot.app/Contents/MacOS/vorpilot
//	/tmp/build/VorPilot.app/Contents/MacOS/vorpilot
//
// What it won't match:
//
//	/tmp/go-build.../main       (bare dev binary)
//	/usr/local/bin/vorpilot     (some hypothetical brew install)
func enclosingAppBundle(exe string) string {
	dir := filepath.Dir(exe)
	// Bound the walk to avoid pathological loops; real bundle paths
	// are at most ~5 levels deep from the binary.
	for i := 0; i < 8; i++ {
		if strings.HasSuffix(dir, ".app") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	return ""
}

// restart_linux.go — Linux helper for spawning the replacement
// process during RestartApp.
//
// Wails' Quit path can propagate signals to the whole process group
// (SIGHUP on TTY detach, SIGTERM via the runtime shutdown, sometimes
// via PGID-0 broadcasts). A freshly exec'd child still in the parent's
// session / process group receives those and dies mid-init — the user
// observes "second window appears, then both close".
//
// Setsid puts the child into a fresh session (new SID, new PGID, no
// controlling TTY). Detaches it from every group-wide or TTY-oriented
// signal the parent's shutdown triggers.
//
// macOS uses a different restart approach (see restart_darwin.go):
// direct fork+exec of the in-bundle binary on macOS still gets pulled
// down by LaunchServices / NSApp coordination even with Setsid, so we
// go through `open -n -a <bundle>` instead. Windows uses
// CREATE_NEW_PROCESS_GROUP via restart_windows.go.

//go:build linux

package backend

import (
	"os"
	"os/exec"
	"syscall"
)

// newRestartCommand builds the command to spawn as replacement. On
// Linux we direct-exec the AppImage path (or the raw binary for
// non-AppImage dev builds); Setsid is applied by configureSpawnedProcess.
func newRestartCommand(exe string, args []string) *exec.Cmd {
	return exec.Command(exe, args...)
}

// configureSpawnedProcess detaches the child into its own session so
// parent-shutdown signals don't kill it. Called from RestartApp
// between newRestartCommand(...) and cmd.Start().
func configureSpawnedProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	// Propagate stdio so terminal-launched binaries keep their log
	// trace across the restart (v0.1.13 observability).
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
}

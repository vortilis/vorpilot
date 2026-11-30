// restart_windows.go — Windows helper for spawning the replacement
// process during RestartApp.
//
// Windows equivalent of the Unix/Linux Setsid detach: give the child
// its own process group so the parent's Ctrl-C / job-object /
// console-close signals don't propagate down. Without this, the
// child inherits the parent's process group; when wails tears down
// the parent, the group-bound console signal can reach the child
// mid-init.
//
// CREATE_NEW_PROCESS_GROUP documented at:
//   https://learn.microsoft.com/en-us/windows/win32/procthread/process-creation-flags
// Raw flag value 0x00000200 — we don't pull in golang.org/x/sys/windows
// just for a single constant.

//go:build windows

package backend

import (
	"os"
	"os/exec"
	"syscall"
)

const createNewProcessGroup uint32 = 0x00000200

// newRestartCommand builds the command to spawn as replacement. On
// Windows we direct-exec the .exe with the original args.
func newRestartCommand(exe string, args []string) *exec.Cmd {
	return exec.Command(exe, args...)
}

// configureSpawnedProcess isolates the child from the parent's
// process group so the parent's shutdown signals don't cascade.
// Called from RestartApp between newRestartCommand(...) and cmd.Start().
func configureSpawnedProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewProcessGroup,
	}
	// Propagate stdio so terminal-launched .exe builds keep their log
	// trace across the restart.
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
}

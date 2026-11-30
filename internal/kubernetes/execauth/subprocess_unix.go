//go:build !windows

// subprocess_unix.go — Unix (!windows) subprocess configuration for the execfork engine.
// Uses POSIX process groups (Setpgid + Kill on negative PID) so cancellation
// reaches the entire process tree (including grandchildren such as tsh
// helpers and gcloud sub-binaries).
//
// Supported OSes: linux, darwin (Scout's targeted POSIX platforms — see
// internal/core/operations/process_check_unix.go for the project-wide
// convention). Other POSIX targets (freebsd, openbsd, etc.) will compile by
// inheritance but are untested; cross-compile gate is Linux+Darwin only.
// Non-POSIX targets (plan9, js) must add an explicit _<os>.go file — the
// !windows tag intentionally excludes them so a build error catches the gap
// (syscall.SysProcAttr.Setpgid does not exist on those platforms).
//
// The Setpgid syscall is POSIX-standard and behaves identically on Linux and
// Darwin: the child gets its own process group whose PGID equals its PID;
// syscall.Kill(-pgid, SIGKILL) signals every member of that group. Permission
// check passes because the parent owns the child PID (same real-uid).
package execauth

import (
	"os/exec"
	"syscall"
	"time"
)

// configureSubprocess sets up the child to run in its own process group and
// installs a cmd.Cancel hook that SIGKILLs the whole group on context
// cancellation. cmd.WaitDelay gives the child a grace window to exit cleanly
// before the kernel issues SIGKILL (handled by exec.CommandContext + Cancel).
func configureSubprocess(cmd *exec.Cmd, killGrace time.Duration) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// Negative PID = process *group*. Kills the child AND every
		// descendant that did not detach from the group. Without the
		// negative sign we'd leak grandchildren — the whole point of
		// the group kill.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = killGrace
}

//go:build !windows

// cloud_cli_unix.go — the process tree of a cloud CLI run on macOS and Linux:
// the CLI leads a session, and so a process group, of its own, and the whole
// group is killed on cancel or timeout and after the run (a sign-in that
// finished keeps it: the browser it opened lives on).
//
// A session of its own also leaves the CLI without the terminal the app may
// have been started from (`wails dev`, an app opened from a shell): a CLI
// that asks for input — aws's MFA code — then fails at once on its empty
// input, rather than stopping in the background on the terminal until the
// run times out.
package backend

import (
	"os/exec"
	"syscall"
)

// cloudProcess is a started run's process group.
type cloudProcess struct {
	pgid int
}

// startCloudProcess starts cmd as the leader of a new session (and process
// group), killed whole when cmd's context ends.
func startCloudProcess(cmd *exec.Cmd) (*cloudProcess, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &cloudProcess{pgid: cmd.Process.Pid}, nil
}

// finish kills what is left of the group unless keep: a child the CLI left
// running (the leader itself is gone, the group stays while members do).
func (p *cloudProcess) finish(keep bool) {
	if !keep {
		_ = syscall.Kill(-p.pgid, syscall.SIGKILL)
	}
}

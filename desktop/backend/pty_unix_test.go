// pty_unix_test.go - a closed or exited local shell leaves no zombie (macOS, Linux)
//
// Runs a real /bin/sh in a real PTY (creack), as CreateShell does, and checks
// the process table: an unwaited shell stays a zombie child ("Z" in ps) until
// the test process — in the app, Desktop — exits.

//go:build !windows

package backend

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// processState returns ps's state letter for pid, "" once the process is gone.
// Without ps the test cannot tell, so it fails rather than pass unchecked.
func processState(t *testing.T, pid int) string {
	t.Helper()
	if _, err := exec.LookPath("ps"); err != nil {
		t.Fatalf("ps is needed to read the process table: %v", err)
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	state := strings.TrimSpace(string(out))
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && state == "" {
		return "" // ps exits 1 with no output when there is no such process
	}
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	return state
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		state := processState(t, pid)
		if state == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell %d still in the process table with state %q", pid, state)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitDead waits for a process that is not the test's own child to end. A
// zombie counts as ended: an orphan is reparented to the init process, whose
// reaping is not the app's to do — and a CI container's PID 1 may never reap.
// (waitGone, for the test's own children, holds a zombie as a leak.)
func waitDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		state := processState(t, pid)
		if state == "" || strings.HasPrefix(state, "Z") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d still running with state %q", pid, state)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startTestShell(t *testing.T, args ...string) (*exec.Cmd, ptyConn) {
	t.Helper()
	cmd := exec.Command("/bin/sh", args...)
	pty, err := startPTY(cmd, 24, 80)
	if err != nil {
		t.Fatalf("startPTY: %v", err)
	}
	reapShell(cmd)
	return cmd, pty
}

func TestClosedShellLeavesNoZombie(t *testing.T) {
	cmd, pty := startTestShell(t)
	session := &ShellSession{ID: "t", Cmd: cmd, Pty: pty, cancel: func() {}}
	session.Close()
	waitGone(t, cmd.Process.Pid)
}

func TestExitedShellLeavesNoZombie(t *testing.T) {
	cmd, pty := startTestShell(t, "-c", "exit 0")
	defer pty.Close()
	waitGone(t, cmd.Process.Pid)
}

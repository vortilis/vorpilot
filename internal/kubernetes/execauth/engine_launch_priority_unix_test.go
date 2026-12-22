//go:build !windows

// engine_launch_priority_unix_test.go — the lowered launch priority on Unix
// (engine_launch_priority.go):
//   - lowerStartedPriority renices the whole process group, including a child
//     that existed before the call — what a single-process renice would miss;
//   - through a real GetCredsEager, a non-interactive Silent-class launch runs at
//     launchNiceness, while an interactive launch, a plugin of another class and
//     an engine without the option run at the test process's own nice.
//
// The plugins hold until the test releases them, and the test polls for the
// expected value up to a deadline, so nothing depends on a fixed sleep.
package execauth

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const pollDeadline = 10 * time.Second

// niceOf reads a process's nice value through ps.
func niceOf(t *testing.T, pid int) int {
	t.Helper()
	out, err := exec.Command("ps", "-o", "nice=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatalf("ps for pid %d: %v", pid, err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("parse nice %q: %v", out, err)
	}
	return n
}

// waitPid polls for a file holding a pid and returns it.
func waitPid(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(pollDeadline)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(path); err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no pid in %s within %v", path, pollDeadline)
	return 0
}

// waitNice polls until pid runs at want, or fails at the deadline.
func waitNice(t *testing.T, what string, pid, want int) {
	t.Helper()
	deadline := time.Now().Add(pollDeadline)
	got := niceOf(t, pid)
	for got != want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		got = niceOf(t, pid)
	}
	if got != want {
		t.Errorf("%s nice = %d, want %d", what, got, want)
	}
}

// heldScript forks a child that records its pid, records its own, and both wait
// for the release file before the parent prints a token.
func heldScript(dir string) (script, selfFile, childFile, release string) {
	selfFile = filepath.Join(dir, "self")
	childFile = filepath.Join(dir, "child")
	release = filepath.Join(dir, "release")
	wait := `while [ ! -e ` + release + ` ]; do sleep 0.02; done`
	script = `sh -c 'echo $$ > ` + childFile + `; ` + wait + `' &
echo $$ > ` + selfFile + `
` + wait + `
wait
printf '{"kind":"ExecCredential","apiVersion":"` + execAPIV1 + `","status":{"token":"tok-nice"}}'`
	return script, selfFile, childFile, release
}

func ownNice(t *testing.T) int {
	t.Helper()
	return niceOf(t, os.Getpid())
}

func TestLowerStartedPriority_RenicesTheWholeGroup(t *testing.T) {
	if base := ownNice(t); base >= launchNiceness {
		t.Skipf("the test runs at nice %d already; nothing to lower", base)
	}
	script, selfFile, childFile, release := heldScript(t.TempDir())
	cmd := exec.Command("sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // as configureSubprocess does
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		_ = os.WriteFile(release, nil, 0o600)
		_ = cmd.Wait()
	})
	child := waitPid(t, childFile) // the child exists BEFORE the renice
	waitPid(t, selfFile)

	if err := lowerStartedPriority(cmd.Process.Pid); err != nil {
		t.Fatalf("lowerStartedPriority: %v", err)
	}
	waitNice(t, "group leader", cmd.Process.Pid, launchNiceness)
	waitNice(t, "child forked before the renice", child, launchNiceness)
}

func TestLowPriorityLaunches_EndToEnd(t *testing.T) {
	base := ownNice(t)
	if base >= launchNiceness {
		t.Skipf("the test runs at nice %d already; nothing to lower", base)
	}
	cases := []struct {
		name           string
		option         bool
		reqInteractive bool
		silentClass    bool
		want           int
	}{
		{"background Silent launch is lowered", true, false, true, launchNiceness},
		{"interactive launch keeps normal priority", true, true, true, base},
		{"a plugin that may prompt keeps normal priority", true, false, false, base},
		{"option off keeps normal priority", false, false, true, base},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script, selfFile, childFile, release := heldScript(t.TempDir())
			cfg := &clientcmdapi.ExecConfig{
				Command:         "sh",
				Args:            []string{"-c", script},
				APIVersion:      execAPIV1,
				InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
			}
			e := NewEngine(context.Background(), 30*time.Second, 30*time.Second, time.Second, noopLogger{},
				WithLowPriorityLaunches(tc.option))
			t.Cleanup(e.Shutdown)

			done := make(chan error, 1)
			go func() {
				_, err := e.GetCredsEager(context.Background(), tc.reqInteractive, true, "nice-cluster", cfg, nil,
					CooldownOpts{SilentClass: tc.silentClass})
				done <- err
			}()
			self, child := waitPid(t, selfFile), waitPid(t, childFile)
			if tc.want == base {
				// Nothing is installed to lower these; give a wrong hook time to show.
				time.Sleep(100 * time.Millisecond)
			}
			waitNice(t, "plugin", self, tc.want)
			waitNice(t, "plugin child", child, tc.want)

			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatalf("release: %v", err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("GetCredsEager: %v", err)
				}
			case <-time.After(pollDeadline):
				t.Fatalf("the plugin did not finish after release")
			}
		})
	}
}

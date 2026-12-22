// exec_onstarted_test.go — tests for Scout patch P13 (execfork/PATCHES.md): the
// post-start callback. The setter is set-if-nil; the hook receives the pid of the
// process that actually runs; a process that never starts never reaches the hook;
// and splitting cmd.Run() into Start + Wait leaves the returned errors as they
// were (a missing binary, a non-zero exit, a ctx done before start or fired
// mid-run). POSIX-only where a shell plugin runs.
package execfork

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd/api"
)

func TestSetOnStarted_SetIfNil(t *testing.T) {
	a := &Authenticator{}
	var got []int
	a.SetOnStarted(func(pid int) { got = append(got, pid) })
	a.SetOnStarted(func(int) { t.Fatalf("second SetOnStarted must be a no-op (first wins)") })
	a.onStarted(7)
	if len(got) != 1 || got[0] != 7 {
		t.Fatalf("first callback must win and receive the pid, got %v", got)
	}
}

// shellAuthenticator builds an Authenticator whose plugin is `sh -c script`.
func shellAuthenticator(t *testing.T, script string) *Authenticator {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	return newSeamAuthenticatorForCfg(t, &api.ExecConfig{
		Command:         "sh",
		Args:            []string{"-c", script},
		APIVersion:      "client.authentication.k8s.io/v1",
		InteractiveMode: api.NeverExecInteractiveMode,
	})
}

func TestOnStarted_ReceivesThePluginPid(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	// The started process is the shell itself, so $$ is its pid.
	a := shellAuthenticator(t, `echo $$ > `+pidFile+`; printf '{"kind":"ExecCredential","apiVersion":"client.authentication.k8s.io/v1","status":{"token":"tok-p13"}}'`)
	var pids []int
	a.SetOnStarted(func(pid int) { pids = append(pids, pid) })

	a.mu.Lock()
	err := a.refreshCredsLocked()
	a.mu.Unlock()
	if err != nil {
		t.Fatalf("refreshCredsLocked: %v", err)
	}
	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("read pid file: %v", readErr)
	}
	want, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	if len(pids) != 1 || pids[0] != want {
		t.Fatalf("hook must fire once with the plugin's pid %d, got %v", want, pids)
	}
}

func TestOnStarted_NonZeroExitKeepsRunError(t *testing.T) {
	a := shellAuthenticator(t, "exit 3")
	calls := 0
	a.SetOnStarted(func(int) { calls++ })

	a.mu.Lock()
	err := a.refreshCredsLocked()
	a.mu.Unlock()

	// wrapCmdRunErrorLocked words an *exec.ExitError by its exit code; that it
	// still does so proves Wait handed it the error Run would have.
	if err == nil || !strings.Contains(err.Error(), "exit code 3") {
		t.Fatalf("a non-zero exit must be reported with its exit code, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("the process started, so the hook fires once, got %d", calls)
	}
}

// The engine's factory builds a CommandContext; a ctx that is done before start
// (no launch slot) or fires mid-run (the timeout kill) must reach the caller as
// it did through Run.
func TestOnStarted_ContextKillKeepsRunError(t *testing.T) {
	t.Run("ctx done before start: no process, no hook", func(t *testing.T) {
		a := shellAuthenticator(t, "sleep 5")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		a.SetNewCmd(func(name string, args ...string) *exec.Cmd { return exec.CommandContext(ctx, name, args...) })
		a.SetOnStarted(func(int) { t.Fatalf("no process started, the hook must not fire") })

		a.mu.Lock()
		err := a.refreshCredsLocked()
		a.mu.Unlock()

		runErr := exec.CommandContext(ctx, "sh", "-c", "sleep 5").Run()
		if err == nil || runErr == nil || !strings.Contains(err.Error(), runErr.Error()) {
			t.Fatalf("a dead ctx must fail as Run did (%v), got %v", runErr, err)
		}
	})

	t.Run("ctx fires mid-run: hook once, killed like Run", func(t *testing.T) {
		a := shellAuthenticator(t, "sleep 5")
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		a.SetNewCmd(func(name string, args ...string) *exec.Cmd { return exec.CommandContext(ctx, name, args...) })
		calls := 0
		a.SetOnStarted(func(int) { calls++ })

		a.mu.Lock()
		err := a.refreshCredsLocked()
		a.mu.Unlock()

		runCtx, runCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer runCancel()
		runErr := exec.CommandContext(runCtx, "sh", "-c", "sleep 5").Run()
		// The fork rewords an *exec.ExitError; compare with its wording of Run's error.
		a.mu.Lock()
		want := a.wrapCmdRunErrorLocked(runErr)
		a.mu.Unlock()
		if err == nil || runErr == nil || err.Error() != want.Error() {
			t.Fatalf("a killed plugin must fail as Run did (%v), got %v", want, err)
		}
		if calls != 1 {
			t.Fatalf("the process started, so the hook fires once, got %d", calls)
		}
	})
}

func TestOnStarted_MissingBinaryNeverReachesHook(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-plugin")
	a := newSeamAuthenticatorForCfg(t, &api.ExecConfig{
		Command:         missing,
		APIVersion:      "client.authentication.k8s.io/v1",
		InteractiveMode: api.NeverExecInteractiveMode,
	})
	a.SetOnStarted(func(int) { t.Fatalf("no process started, the hook must not fire") })

	a.mu.Lock()
	err := a.refreshCredsLocked()
	a.mu.Unlock()

	// Run and Start fail the same way for a missing binary; the fork wraps it the
	// same way it did before the split.
	runErr := exec.Command(missing).Run()
	if err == nil || runErr == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("a missing binary must fail as Run did (%v), got %v", runErr, err)
	}
}

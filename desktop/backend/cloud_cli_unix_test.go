//go:build !windows

// cloud_cli_unix_test.go — the cloud CLI runner on macOS and Linux, with
// shell scripts standing in for the CLIs:
//   - output, exit code, stderr returned on exit 0 too;
//   - the run's environment: KUBECONFIG always the call's, the non-interactive
//     settings, the call's pins winning, shell locations only where missing;
//   - a run leads a session of its own;
//   - a timeout and a cancel kill the whole process group; a child left holding
//     the output ends the run after the wait delay and is killed, unless the
//     run is a sign-in that succeeded;
//   - output over the limit, stderr kept to its limit, a missing tool, a call
//     without its own KUBECONFIG, arguments cmd.exe would act on.
//
// The shell's variables themselves: shellenv_test.go, shellenv_unix_test.go.
package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// writeScript writes an executable sh script named name into dir.
func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// testRunner runs tools from dir only, with short bounds.
func testRunner(dir string, base []string) *cloudRunner {
	r := newCloudRunner(newCloudShellEnv())
	r.lookPath = func(name string) (string, error) {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err != nil {
			return "", err
		}
		return path, nil
	}
	r.baseEnv = func(context.Context) []string { return base }
	r.timeouts = map[cloudCallKind]time.Duration{cloudCallList: 2 * time.Second, cloudCallSignIn: 2 * time.Second}
	r.waitDelay = 300 * time.Millisecond
	return r
}

// readPid waits for the pid a script wrote to path (waitGone, pty_unix_test.go,
// then waits for that process to leave the process table).
func readPid(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid in %s", path)
	return 0
}

func TestCloudRun_OutputAndExitCode(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `echo "out $1"; echo "warn" >&2; exit 3`)
	got, err := testRunner(dir, nil).run(context.Background(), cloudCall{Tool: "tool", Args: []string{"a"}, Kubeconfig: "/k"})
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Stdout) != "out a\n" || got.Stderr != "warn\n" || got.ExitCode != 3 {
		t.Fatalf("result = %+v", got)
	}
}

func TestCloudRun_StderrOnSuccess(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `echo "[]"; echo "List results may be incomplete" >&2`)
	got, err := testRunner(dir, nil).run(context.Background(), cloudCall{Tool: "tool", Kubeconfig: "/k"})
	if err != nil || got.ExitCode != 0 || !strings.Contains(got.Stderr, "incomplete") {
		t.Fatalf("result = %+v, err = %v", got, err)
	}
}

func TestCloudRun_Environment(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `env`)
	base := []string{"KUBECONFIG=/user/selection", "AWS_PAGER=less", "AWS_PROFILE=shell", "HOME=/h"}
	call := cloudCall{Tool: "tool", Env: []string{"AWS_PROFILE=pinned"}, Kubeconfig: "/private/k"}
	got, err := testRunner(dir, base).run(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	env := newEnvList(strings.Split(strings.TrimSpace(string(got.Stdout)), "\n"))
	want := map[string]string{
		"KUBECONFIG": "/private/k", "AWS_PAGER": "", "AWS_PROFILE": "pinned", "HOME": "/h",
		"CLOUDSDK_CORE_DISABLE_PROMPTS": "1", "AWS_CLI_AUTO_PROMPT": "off",
	}
	for name, value := range want {
		if !env.has(name) || env.values[name] != value {
			t.Errorf("%s = %q, want %q", name, env.values[name], value)
		}
	}
}

// A run waits for the read of the login shell to end before it looks the
// tool up (that read sets PATH) and outside its own timeout; it then has the
// shell's locations. Cancelled while it waits, it says so.
func TestCloudRun_WaitsForTheShellRead(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `env`)
	t.Setenv("CLOUDSDK_CONFIG", "")
	_ = os.Unsetenv("CLOUDSDK_CONFIG")
	st := newShellEnvState()
	st.set(ShellEnvStatus{Waiting: true}, nil, false) // a late answer still awaited
	r := testRunner(dir, nil)
	r.baseEnv = newCloudRunner(&cloudShellEnv{wait: st.cloudVars}).baseEnv
	r.timeouts[cloudCallList] = time.Second
	looked := make(chan struct{}, 1)
	lookPath := r.lookPath
	r.lookPath = func(name string) (string, error) {
		looked <- struct{}{}
		return lookPath(name)
	}

	done := make(chan error, 1)
	var got cloudResult
	go func() {
		var err error
		got, err = r.run(context.Background(), cloudCall{Tool: "tool", Kubeconfig: "/k"})
		done <- err
	}()
	time.Sleep(1200 * time.Millisecond) // past the run's timeout
	select {
	case <-looked:
		t.Fatal("the tool was looked up before the read ended")
	default:
	}
	st.set(ShellEnvStatus{}, map[string]string{"CLOUDSDK_CONFIG": "/shell/gcloud"}, false)
	st.settle()
	if err := <-done; err != nil {
		t.Fatalf("err = %v: the wait is not the run timing out", err)
	}
	if !strings.Contains(string(got.Stdout), "CLOUDSDK_CONFIG=/shell/gcloud") {
		t.Errorf("the shell's location is missing from the run: %s", got.Stdout)
	}

	waiting := newShellEnvState()
	waiting.set(ShellEnvStatus{Waiting: true}, nil, false)
	r.baseEnv = newCloudRunner(&cloudShellEnv{wait: waiting.cloudVars}).baseEnv
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := r.run(ctx, cloudCall{Tool: "tool", Kubeconfig: "/k"}); !errors.Is(err, errCloudCancelled) {
		t.Fatalf("cancelled while waiting: err = %v", err)
	}
}

func TestWithCloudLocations_OnlyMissing(t *testing.T) {
	base := []string{"AWS_CONFIG_FILE=/app/aws"}
	shell := map[string]string{"AWS_CONFIG_FILE": "/shell/aws", "CLOUDSDK_CONFIG": "/shell/gcloud", "AWS_PROFILE": "dev"}
	env := newEnvList(withCloudLocations(base, shell))
	if env.values["AWS_CONFIG_FILE"] != "/app/aws" {
		t.Errorf("the app's own location was replaced: %q", env.values["AWS_CONFIG_FILE"])
	}
	if env.values["CLOUDSDK_CONFIG"] != "/shell/gcloud" {
		t.Errorf("CLOUDSDK_CONFIG = %q, want the shell's", env.values["CLOUDSDK_CONFIG"])
	}
	if env.has("AWS_PROFILE") {
		t.Error("AWS_PROFILE from the shell went into the run: only locations do")
	}
}

func TestCloudRun_TimeoutKillsGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	writeScript(t, dir, "tool", `sleep 30 & echo $! > `+pidFile+`; sleep 30`)
	r := testRunner(dir, nil)
	r.timeouts[cloudCallList] = 300 * time.Millisecond
	start := time.Now()
	_, err := r.run(context.Background(), cloudCall{Tool: "tool", Kubeconfig: "/k"})
	if !errors.Is(err, errCloudTimeout) {
		t.Fatalf("err = %v, want timeout", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the run took %v after its timeout", time.Since(start))
	}
	waitDead(t, readPid(t, pidFile)) // the script's child, an orphan once the group is killed
}

func TestCloudRun_CancelKillsGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	writeScript(t, dir, "tool", `sleep 30 & echo $! > `+pidFile+`; sleep 30`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		readPid(t, pidFile)
		cancel()
	}()
	_, err := testRunner(dir, nil).run(ctx, cloudCall{Tool: "tool", Kubeconfig: "/k"})
	if !errors.Is(err, errCloudCancelled) {
		t.Fatalf("err = %v, want cancelled", err)
	}
	waitDead(t, readPid(t, pidFile))
}

// A run leads a session of its own: no terminal the app was started from
// reaches it (a CLI asking for input fails instead of stopping on it).
func TestCloudRun_OwnSession(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "tool.pid")
	writeScript(t, dir, "tool", `echo $$ > `+pidFile+`; sleep 1`)
	done := make(chan error, 1)
	go func() {
		_, err := testRunner(dir, nil).run(context.Background(), cloudCall{Tool: "tool", Kubeconfig: "/k"})
		done <- err
	}()
	pid := readPid(t, pidFile)
	// x/sys/unix: package syscall has no Getsid on Linux.
	if sid, err := unix.Getsid(pid); err != nil || sid != pid {
		t.Errorf("session of the run = %d (%v), want its own (%d)", sid, err, pid)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A child that keeps stdout open: the run ends after the wait delay and the
// child goes — except after a sign-in that succeeded, whose children stay;
// a failed sign-in's go.
func TestCloudRun_LeftoverChild(t *testing.T) {
	for _, tc := range []struct {
		kind cloudCallKind
		exit string
		keep bool
	}{
		{cloudCallList, "0", false},
		{cloudCallSignIn, "0", true},
		{cloudCallSignIn, "1", false},
	} {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "child.pid")
		writeScript(t, dir, "tool", `sleep 30 & echo $! > `+pidFile+`; exit `+tc.exit)
		if _, err := testRunner(dir, nil).run(context.Background(), cloudCall{Tool: "tool", Kubeconfig: "/k", Kind: tc.kind}); err != nil {
			t.Fatalf("%+v: err = %v", tc, err)
		}
		pid := readPid(t, pidFile)
		if !tc.keep {
			waitDead(t, pid)
			continue
		}
		time.Sleep(500 * time.Millisecond) // a kill would have landed by now
		if state := processState(t, pid); state == "" || strings.HasPrefix(state, "Z") {
			t.Fatalf("a successful sign-in's child is gone (state %q)", state)
		}
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func TestCloudRun_ArgumentsChecked(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `exit 0`)
	r := testRunner(dir, nil)
	for _, arg := range []string{"--name=a&b", "--name=100%", "--name=\"x\"", "--name=a|b", "--name=a\nb", "--name=!x"} {
		if _, err := r.run(context.Background(), cloudCall{Tool: "tool", Args: []string{arg}, Kubeconfig: "/k"}); !errors.Is(err, errCloudArgument) {
			t.Errorf("%q: err = %v", arg, err)
		}
	}
	allowed := []string{"--format=json(name,location)", "--resource-group=rg(1)", "--account=a.b@c.d", "--location=europe-west1"}
	if _, err := r.run(context.Background(), cloudCall{Tool: "tool", Args: allowed, Kubeconfig: "/k"}); err != nil {
		t.Errorf("ordinary arguments refused: %v", err)
	}
}

func TestCloudRun_StderrLimit(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `head -c 4096 /dev/zero | tr '\0' 'e' >&2`)
	r := testRunner(dir, nil)
	r.stderrLimit = 100
	got, err := r.run(context.Background(), cloudCall{Tool: "tool", Kubeconfig: "/k"})
	if err != nil || len(got.Stderr) != 100 {
		t.Fatalf("stderr %d bytes, err %v: want the first 100 and no failure", len(got.Stderr), err)
	}
}

func TestCloudRun_Refusals(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `head -c 2048 /dev/zero`)
	r := testRunner(dir, nil)
	r.stdoutLimit = 1024
	if _, err := r.run(context.Background(), cloudCall{Tool: "tool", Kubeconfig: "/k"}); !errors.Is(err, errCloudOutputTooLarge) {
		t.Errorf("over the limit: err = %v", err)
	}
	if _, err := r.run(context.Background(), cloudCall{Tool: "missing", Kubeconfig: "/k"}); !errors.Is(err, errCloudNotInstalled) {
		t.Errorf("missing tool: err = %v", err)
	}
	if _, err := r.run(context.Background(), cloudCall{Tool: "tool"}); !errors.Is(err, errCloudNoPrivateConfig) {
		t.Errorf("no KUBECONFIG: err = %v", err)
	}
}

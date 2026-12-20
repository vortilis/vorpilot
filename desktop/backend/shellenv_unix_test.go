//go:build !windows

// shellenv_unix_test.go — real shells for the read of the login shell, with
// a home of their own:
//   - /bin/sh -l -i reads .profile and the file its ENV names: noise there
//     leaves PATH and the cloud variables whole, and a key's value never
//     leaves the shell;
//   - a startup file that hangs: no answer, and stop ends the session, by
//     SIGKILL after the grace when it ignores SIGHUP; the app's quit ends it
//     at once (seen by a heartbeat file that stops changing, not by the pid,
//     which a zombie would keep);
//   - the end marker cut across writes, and the output limit;
//   - a startup file that exits: an exit without an answer;
//   - a slow exit after the end marker (.zlogout) does not hold the answer;
//   - the shell's starting environment.
package backend

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var errNoShellForTest = errors.New("no such shell")

// shellHome makes a home with .profile setting ENV to .shrc, holding rc.
func shellHome(t *testing.T, profile, rc string) string {
	t.Helper()
	home := t.TempDir()
	profile = "export ENV=\"$HOME/.shrc\"\n" + profile
	if err := os.WriteFile(filepath.Join(home, ".profile"), []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".shrc"), []byte(rc), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return home
}

// runShell starts shell -l -i with the read's script and waits up to wait.
func runShell(t *testing.T, shell string, wait time.Duration) (shellResult, func(), string, bool) {
	t.Helper()
	marker := shellMarker()
	result, stop, err := startShell(shell, []string{"-l", "-i", "-c", shellScript(marker)}, marker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	select {
	case res := <-result:
		return res, stop, marker, true
	case <-time.After(wait):
		return shellResult{}, stop, marker, false
	}
}

func TestStartShell_NoiseAndSecrets(t *testing.T) {
	shellHome(t,
		"echo profile noise\nPATH=\"/opt/test-tools/bin:$PATH\"; export PATH\n"+
			"export AWS_PROFILE=dev AWS_ACCESS_KEY_ID=key-value-for-test\n",
		"echo rc noise; printf 'PATH=/printed/by/rc\\n'\nexport CLOUDSDK_CONFIG=\"$HOME/gcloud\"\n")
	res, _, marker, ok := runShell(t, "/bin/sh", 5*time.Second)
	if !ok {
		t.Fatal("no result")
	}
	path, cloud, answered := parseShellAnswer(res, marker)
	if !answered {
		t.Fatalf("no answer in %q", res.out)
	}
	if !strings.HasPrefix(path, "/opt/test-tools/bin:") {
		t.Errorf("PATH = %q, want the one .profile set", path)
	}
	if cloud["AWS_PROFILE"] != "dev" || cloud["AWS_ACCESS_KEY_ID"] != cloudShellPresent || !strings.HasSuffix(cloud["CLOUDSDK_CONFIG"], "/gcloud") {
		t.Errorf("cloud = %v: .shrc not read, or a variable lost", cloud)
	}
	if strings.Contains(string(res.out), "key-value-for-test") {
		t.Error("the key's value left the shell")
	}
}

// heartbeat is a startup file that counts into $HOME/beat for ever; with
// ignoreHUP it ignores SIGHUP, as do the commands it starts.
func heartbeat(ignoreHUP bool) string {
	rc := "i=0; while :; do i=$((i+1)); echo $i > \"$HOME/beat\"; sleep 0.1; done\n"
	if ignoreHUP {
		rc = "trap '' HUP\n" + rc
	}
	return rc
}

// startHanging starts /bin/sh on a heartbeat startup file and returns its
// stop and the beat file, once the file has run.
func startHanging(t *testing.T, ignoreHUP bool) (func(), string) {
	t.Helper()
	beat := filepath.Join(shellHome(t, "", heartbeat(ignoreHUP)), "beat")
	_, stop, _, ok := runShell(t, "/bin/sh", 500*time.Millisecond)
	if ok {
		t.Fatal("a hanging startup file gave a result")
	}
	if _, err := os.Stat(beat); err != nil {
		t.Fatal("the startup file never ran")
	}
	return stop, beat
}

// assertStopped fails unless the beat file stops changing after settle.
func assertStopped(t *testing.T, beat string, settle time.Duration) {
	t.Helper()
	time.Sleep(settle)
	first, _ := os.ReadFile(beat)
	time.Sleep(500 * time.Millisecond)
	if second, _ := os.ReadFile(beat); string(first) != string(second) {
		t.Fatal("the startup file still runs")
	}
}

func TestStartShell_HangThenStop(t *testing.T) {
	stop, beat := startHanging(t, false)
	stop()
	assertStopped(t, beat, 300*time.Millisecond) // SIGHUP is enough
}

// A session that ignores SIGHUP goes by SIGKILL after the grace.
func TestStartShell_HangIgnoringHUP(t *testing.T) {
	stop, beat := startHanging(t, true)
	stop()
	assertStopped(t, beat, shellStopGrace+500*time.Millisecond)
}

// The app's quit ends a shell still running at once, without the grace.
func TestStopShellEnv_KillsAtOnce(t *testing.T) {
	_, beat := startHanging(t, true)
	StopShellEnv()
	assertStopped(t, beat, 300*time.Millisecond)
}

// The end marker counts when its line is whole, however the writes cut it;
// nothing past the output limit is kept or read.
func TestShellOutput_Lines(t *testing.T) {
	o := newShellOutput("MARK")
	for _, p := range []string{"noise MARK\nMA", "RK\nPATH=/a\r\n", "MARK"} {
		_, _ = o.Write([]byte(p))
	}
	if o.isAnswered() {
		t.Fatal("answered before the end marker's line ended")
	}
	_, _ = o.Write([]byte("\r\nafter\n"))
	if !o.isAnswered() {
		t.Fatal("no answer after the end marker's line")
	}
	if lines, _ := markedLines(o.bytes(), "MARK"); len(lines) != 1 || lines[0] != "PATH=/a" {
		t.Fatalf("lines = %q", lines)
	}

	full := newShellOutput("MARK")
	if n, err := full.Write([]byte(strings.Repeat("x", shellOutputLimit) + "\n")); n != shellOutputLimit+1 || err != nil {
		t.Fatalf("write = %d, %v: a full buffer must not fail the shell", n, err)
	}
	_, _ = full.Write([]byte("MARK\nPATH=/a\nMARK\n"))
	if full.isAnswered() || len(full.bytes()) != shellOutputLimit {
		t.Fatalf("past the limit: answered %v, kept %d bytes", full.isAnswered(), len(full.bytes()))
	}
}

func TestStartShell_ExitWithoutAnswer(t *testing.T) {
	shellHome(t, "", "exit 3\n")
	res, _, marker, ok := runShell(t, "/bin/sh", 5*time.Second)
	if !ok {
		t.Fatal("an exiting shell gave no result")
	}
	if _, _, answered := parseShellAnswer(res, marker); answered || res.answered {
		t.Fatalf("an exit was taken as an answer: %q", res.out)
	}
}

// A shell that is slow to end after its answer (a .zlogout): the answer
// counts at the end marker, and SIGHUP ends the rest.
func TestStartShell_SlowExitAfterAnswer(t *testing.T) {
	dir := t.TempDir()
	shellHome(t, "", "")
	shell := writeScript(t, dir, "zsh", `/bin/sh -c "$4"; sleep 30`)
	start := time.Now()
	res, _, marker, ok := runShell(t, shell, 5*time.Second)
	if !ok || !res.answered {
		t.Fatalf("no answer: %+v", res)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("the answer took %v", time.Since(start))
	}
	if _, _, answered := parseShellAnswer(res, marker); !answered {
		t.Fatalf("answer not read: %q", res.out)
	}
}

func TestShellStartEnv(t *testing.T) {
	environ := []string{
		"HOME=/h", "USER=u", "LOGNAME=u", "PATH=/app/bin", "ZDOTDIR=/z", "LANG=de_DE.UTF-8",
		"LC_ALL=de_DE.UTF-8", "LC_EMPTY=", "TMPDIR=/t/", "AWS_SECRET_ACCESS_KEY=s", "KUBECONFIG=/k",
	}
	env := shellStartEnv("/bin/zsh", environ)
	want := []string{
		"HOME=/h", "USER=u", "LOGNAME=u", "SHELL=/bin/zsh", "TERM=dumb", "PATH=" + shellBasePATH,
		"ZDOTDIR=/z", "LANG=de_DE.UTF-8", "TMPDIR=/t/", "LC_ALL=de_DE.UTF-8",
	}
	if !slices.Equal(env, want) {
		t.Fatalf("env = %v, want %v", env, want)
	}
	// No USER from the app: the account's name.
	for _, kv := range shellStartEnv("/bin/zsh", []string{"HOME=/h"}) {
		if kv == "USER=" || kv == "LOGNAME=" {
			t.Errorf("%s: empty, want the account's name", kv)
		}
	}
}

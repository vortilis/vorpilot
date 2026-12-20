//go:build !windows

// shellenv_unix.go — runs the login shell that shellenv.go reads: in a
// session of its own (no terminal, so an interactive shell cannot stop on
// terminal access), input from /dev/null, output read as it comes and
// bounded. Once the end marker arrives the session gets SIGHUP, as when a
// terminal closes; a shell given up on gets SIGHUP, then SIGKILL after
// shellStopGrace; a shell still running when the app quits gets SIGKILL at
// once (killShells), as nothing would be left to send it later. Also the
// shell's starting environment and the known tool folders.
//
// Signals go to the session's group by the leader's pid. After the leader has
// exited, that reaches what its startup files left running, which is the
// intent; with nothing left it fails harmlessly (ESRCH).
package backend

import (
	"bytes"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Bounds of a shell run.
const (
	// shellStopGrace is how long a shell given up on has after SIGHUP before SIGKILL.
	shellStopGrace   = time.Second
	shellOutputLimit = 1 << 20
)

// shellPassedVars are the app's variables a shell gets as they are: where its
// startup files live, and the locale and temp folder they may rely on.
var shellPassedVars = []string{"ZDOTDIR", "XDG_CONFIG_HOME", "LANG", "TMPDIR"}

// liveShells are the groups of the shells whose leader still runs, by its
// pid: killShells ends them when the app quits.
var liveShells = struct {
	sync.Mutex
	groups map[int]bool
}{groups: map[int]bool{}}

// killShells sends SIGKILL to the group of every shell still running. The
// app calls it when it quits (StopShellEnv): without it a shell waiting on a
// hung startup file would outlive the app, and every Restart add one more.
func killShells() {
	liveShells.Lock()
	defer liveShells.Unlock()
	for group := range liveShells.groups {
		_ = syscall.Kill(-group, syscall.SIGKILL)
	}
}

// startShell starts shell with args (shellStarter).
func startShell(shell string, args []string, marker string) (<-chan shellResult, func(), error) {
	cmd := exec.Command(shell, args...)
	cmd.Env = shellStartEnv(shell, os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	setParentDeathSignal(cmd.SysProcAttr)
	out := newShellOutput(marker)
	cmd.Stdout = out
	// A process a startup file left holding the output must not hold the wait.
	cmd.WaitDelay = shellStopGrace
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	group := cmd.Process.Pid // Setsid: the shell leads its own group
	liveShells.Lock()
	liveShells.groups[group] = true
	liveShells.Unlock()

	results := make(chan shellResult, 1)
	var deliver sync.Once
	exited := make(chan struct{})
	go func() {
		select {
		case <-out.answered:
			deliver.Do(func() { results <- shellResult{out: out.bytes(), answered: true} })
			_ = syscall.Kill(-group, syscall.SIGHUP)
		case <-exited:
		}
	}()
	go func() {
		_ = cmd.Wait()
		liveShells.Lock()
		delete(liveShells.groups, group)
		liveShells.Unlock()
		close(exited)
		// Wait has taken all the output (or given up on it): this is the
		// whole answer, or the lack of one.
		deliver.Do(func() { results <- shellResult{out: out.bytes(), answered: out.isAnswered()} })
	}()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			_ = syscall.Kill(-group, syscall.SIGHUP)
			go func() {
				timer := time.NewTimer(shellStopGrace)
				defer timer.Stop()
				select {
				case <-exited:
				case <-timer.C:
					_ = syscall.Kill(-group, syscall.SIGKILL)
				}
			}()
		})
	}
	return results, stop, nil
}

// shellOutput keeps what the shell prints, up to shellOutputLimit, and
// closes answered when the second marker line has come (the lines markedLines
// reads). Each write scans only the lines it completed, so a startup file that
// prints without end costs no more than reading it.
type shellOutput struct {
	marker   []byte
	answered chan struct{}

	mu      sync.Mutex
	data    []byte
	next    int // where the first line not scanned yet starts
	markers int // marker lines seen
	done    bool
}

func newShellOutput(marker string) *shellOutput {
	return &shellOutput{marker: []byte(marker), answered: make(chan struct{})}
}

func (o *shellOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if room := shellOutputLimit - len(o.data); room > 0 {
		o.data = append(o.data, p[:min(len(p), room)]...)
	}
	for !o.done {
		end := bytes.IndexByte(o.data[o.next:], '\n')
		if end < 0 {
			break
		}
		line := bytes.TrimSuffix(o.data[o.next:o.next+end], []byte{'\r'})
		o.next += end + 1
		if bytes.Equal(line, o.marker) {
			o.markers++
			if o.markers == 2 {
				o.done = true
				close(o.answered)
			}
		}
	}
	return len(p), nil
}

func (o *shellOutput) bytes() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]byte(nil), o.data...)
}

func (o *shellOutput) isAnswered() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.done
}

// shellStartEnv is a shell's starting environment: enough for its startup
// files to find home and user, the app's shellPassedVars and LC_*, no
// terminal features, and a PATH a startup file adds to.
func shellStartEnv(shell string, environ []string) []string {
	app := map[string]string{}
	var locale []string
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		app[name] = value
		if strings.HasPrefix(name, "LC_") && value != "" {
			locale = append(locale, kv)
		}
	}
	userName, logName := app["USER"], app["LOGNAME"]
	if userName == "" || logName == "" {
		if u, err := user.Current(); err == nil {
			userName = firstNonEmpty(userName, u.Username)
			logName = firstNonEmpty(logName, u.Username)
		}
	}
	env := []string{
		"HOME=" + app["HOME"],
		"USER=" + userName,
		"LOGNAME=" + logName,
		"SHELL=" + shell,
		"TERM=dumb",
		"PATH=" + shellBasePATH,
	}
	for _, name := range shellPassedVars {
		if value := app[name]; value != "" {
			env = append(env, name+"="+value)
		}
	}
	return append(env, locale...)
}

// knownShellDirs are the folders tools are usually installed in, those that
// exist: what PATH gets when no shell answers (after the login shell's own).
func knownShellDirs(home string) []string {
	candidates := []string{
		"/opt/homebrew/bin", // Homebrew on Apple silicon
		"/usr/local/bin",    // Homebrew on Intel, most installers
		"/usr/local/go/bin",
		"/snap/bin",
	}
	if home != "" {
		candidates = append([]string{
			filepath.Join(home, "google-cloud-sdk", "bin"), // the gcloud installer's default
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, "bin"),
		}, candidates...)
	}
	var dirs []string
	for _, dir := range candidates {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

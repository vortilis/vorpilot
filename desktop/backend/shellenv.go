// shellenv.go — the user's login-shell environment, read once at the app's
// start: PATH in the order the terminal has it, and the cloud variables the
// add-from-cloud wizard starts from (cloud_shellenv.go).
//
// An app opened from the Finder, the Dock or a desktop launcher gets a minimal
// PATH and none of what the shell's startup files set, so exec plugins
// (gke-gcloud-auth-plugin, aws, kubelogin) are not found. Scout looks a plugin
// up in the process environment at every token refresh, so the read runs in
// main before Scout is built, and PATH is set with os.Setenv.
//
// The chain, never two shells started at once:
//  1. an interactive login shell (-l -i: .zshrc / .bashrc, where most tools
//     are set up), waited for shellInteractiveWait;
//  2. without its answer, a login shell (-l), waited for shellLoginWait: its
//     PATH first, then the known tool folders, then the inherited PATH;
//  3. without that either, the known folders, then the inherited PATH.
//
// An interactive shell that timed out keeps running in the background until
// shellLateLimit from the start: if it answers, PATH and the cloud variables
// are replaced and the page hears shellEnvChangedEvent. The wizard waits for
// that end (shellEnvState.cloudVars).
//
// A shell has answered once its end marker arrives: its exit code, a slow
// .zlogout or a process a startup file left behind no longer matter. The
// script prints only the variables asked for, filtered inside the shell, and
// of the AWS keys only that they are set, so secrets never reach the app.
// Nothing the shell prints is logged. Windows has no login shell: its GUI apps
// get the user's variables already (status not-applicable).
package backend

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Where the app's PATH came from (ShellEnvStatus.Source).
const (
	shellSourceInteractive   = "interactive"
	shellSourceLogin         = "login"
	shellSourceFallback      = "fallback"
	shellSourceNotApplicable = "not-applicable"
)

// Why the interactive shell gave no PATH (ShellEnvStatus.Reason).
const (
	shellReasonTimeout    = "timeout"
	shellReasonNoAnswer   = "no-answer"
	shellReasonNotStarted = "not-started"
)

// shellEnvChangedEvent tells the page the status changed after the start:
// a late answer, or the end of the wait for one.
const shellEnvChangedEvent = "shellenv:changed"

// Bounds of the read.
const (
	shellInteractiveWait = 5 * time.Second
	shellLoginWait       = 2 * time.Second
	shellLateLimit       = 60 * time.Second
	// shellBasePATH is the shell's own PATH at its start (a startup file adds
	// to it) and the end of every PATH the read sets, for a launcher that gave
	// the app none.
	shellBasePATH = "/usr/bin:/bin:/usr/sbin:/sbin"
)

// shellNames are the shells whose `-l -i -c` and printf are known to work;
// another one ($SHELL tcsh, nu, ...) is replaced by the system's default.
var shellNames = map[string]bool{"zsh": true, "bash": true, "sh": true, "ksh": true, "dash": true, "fish": true}

// ShellEnvStatus is how the read went, for the page's banner.
type ShellEnvStatus struct {
	// Source is where PATH came from: interactive, login, fallback (the known
	// folders), or not-applicable (Windows).
	Source string `json:"source"`
	// Reason is why the interactive shell gave no PATH: timeout, no-answer
	// (it exited, or printed no single PATH) or not-started; empty when it answered.
	Reason string `json:"reason"`
	// Shell is the shell's name (zsh); File is the startup file an
	// interactive one reads (~/.zshrc).
	Shell string `json:"shell"`
	File  string `json:"file"`
	// WaitedSeconds is how long the start waited for the interactive shell.
	WaitedSeconds int `json:"waitedSeconds"`
	// Waiting: the interactive shell timed out and may still answer.
	Waiting bool `json:"waiting"`
}

// shellResult is what one shell run printed, given once: when its end marker
// came (answered), or when it exited without one.
type shellResult struct {
	out      []byte
	answered bool
}

// shellStarter starts shell with args; marker is the line that ends the
// answer. The channel gets exactly one value. stop ends the shell's session:
// SIGHUP, then SIGKILL after shellStopGrace if the shell is still there; it
// returns at once and is safe to call more than once and after the shell exited.
type shellStarter func(shell string, args []string, marker string) (<-chan shellResult, func(), error)

// shellEnvState is the read's outcome. Fields after mu are guarded by it.
type shellEnvState struct {
	settled chan struct{} // closed once nothing will change any more

	mu       sync.Mutex
	started  bool
	status   ShellEnvStatus
	cloud    map[string]string // the cloud variables found; never changed in place
	onChange func(ShellEnvStatus)
}

func newShellEnvState() *shellEnvState {
	return &shellEnvState{settled: make(chan struct{})}
}

// startupShellEnv is the app's read (ReadShellEnv).
var startupShellEnv = newShellEnvState()

// Status is the read's status now.
func (s *shellEnvState) Status() ShellEnvStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// setOnChange makes fn hear each later change of the status.
func (s *shellEnvState) setOnChange(fn func(ShellEnvStatus)) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// set records status and the cloud variables; notify tells the listener.
func (s *shellEnvState) set(status ShellEnvStatus, cloud map[string]string, notify bool) {
	s.mu.Lock()
	s.started = true
	s.status = status
	s.cloud = cloud
	fn := s.onChange
	s.mu.Unlock()
	if notify && fn != nil {
		fn(status)
	}
}

// settle says the outcome is final. Called once, after the first set.
func (s *shellEnvState) settle() { close(s.settled) }

// cloudVars waits for the final outcome and returns the cloud variables
// found; nil when there are none, when ctx ends first, or when no read was
// started (tests). Callers must not change the map.
func (s *shellEnvState) cloudVars(ctx context.Context) map[string]string {
	s.mu.Lock()
	started := s.started
	s.mu.Unlock()
	if !started {
		return nil
	}
	select {
	case <-s.settled:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.cloud
	case <-ctx.Done():
		return nil
	}
}

// ReadShellEnv reads the login shell's environment into the process (file
// comment). It returns after at most shellInteractiveWait + shellLoginWait
// and a moment; a late answer is taken in the background.
func ReadShellEnv() {
	if runtime.GOOS == "windows" {
		startupShellEnv.set(ShellEnvStatus{Source: shellSourceNotApplicable}, nil, false)
		startupShellEnv.settle()
		return
	}
	newShellEnvReader().read(startupShellEnv)
}

// StopShellEnv ends at once every shell the read still runs (one still
// awaited for a late answer, one given up on within its grace). The app calls
// it when it quits, Restart included.
func StopShellEnv() {
	killShells()
}

// GetShellEnvStatus is how the read of the login shell went, for the page's
// banner; later changes come as shellEnvChangedEvent.
func (b *ScoutBackend) GetShellEnvStatus() ShellEnvStatus {
	return startupShellEnv.Status()
}

// shellEnvReader runs the chain; its fields are what tests replace.
type shellEnvReader struct {
	shell           string
	file            string
	start           shellStarter
	interactiveWait time.Duration
	loginWait       time.Duration
	lateLimit       time.Duration
	inherited       string   // the PATH the app started with
	knownDirs       []string // the known tool folders that exist
	setPath         func(string) error
	now             func() time.Time
}

func newShellEnvReader() *shellEnvReader {
	shell := loginShell()
	return &shellEnvReader{
		shell:           shell,
		file:            shellStartupFile(shell, os.Getenv),
		start:           startShell,
		interactiveWait: shellInteractiveWait,
		loginWait:       shellLoginWait,
		lateLimit:       shellLateLimit,
		inherited:       os.Getenv("PATH"),
		knownDirs:       knownShellDirs(os.Getenv("HOME")),
		setPath:         func(path string) error { return os.Setenv("PATH", path) },
		now:             time.Now,
	}
}

// read runs the chain into st (file comment).
func (r *shellEnvReader) read(st *shellEnvState) {
	name := filepath.Base(r.shell)
	status := ShellEnvStatus{Shell: name, File: r.file, WaitedSeconds: int(r.interactiveWait / time.Second)}
	began := r.now()
	marker := shellMarker()

	result, stop, err := r.start(r.shell, []string{"-l", "-i", "-c", shellScript(marker)}, marker)
	if err != nil {
		entries := r.applyPath(r.knownDirs)
		log.Printf("shellenv: %s not started: %v; PATH from the known folders, %d entries", name, err, entries)
		status.Source, status.Reason = shellSourceFallback, shellReasonNotStarted
		st.set(status, nil, false)
		st.settle()
		return
	}

	timer := time.NewTimer(r.interactiveWait)
	defer timer.Stop()
	select {
	case res := <-result:
		if path, cloud, ok := parseShellAnswer(res, marker); ok {
			entries := r.applyPath([]string{path})
			log.Printf("shellenv: PATH from %s -l -i in %s, %d entries", name, r.now().Sub(began).Round(time.Millisecond), entries)
			status.Source = shellSourceInteractive
			st.set(status, cloud, false)
			st.settle()
			return
		}
		stop() // what its startup files left in its session
		status.Reason = shellReasonNoAnswer
	case <-timer.C:
		status.Reason = shellReasonTimeout
	}

	source, cloud, outcome := r.readLogin(name)
	log.Printf("shellenv: %s -l -i: %s; %s", name, shellReasonWords(status.Reason, r.interactiveWait), outcome)
	status.Source = source
	status.Waiting = status.Reason == shellReasonTimeout
	st.set(status, cloud, false)
	if !status.Waiting {
		st.settle()
		return
	}
	go r.awaitLate(st, status, cloud, result, stop, marker, began)
}

// readLogin runs the login shell and sets PATH from it and the known folders,
// or from the known folders alone. It returns the source, the login shell's
// cloud variables and the log's words for it.
func (r *shellEnvReader) readLogin(name string) (string, map[string]string, string) {
	marker := shellMarker()
	result, stop, err := r.start(r.shell, []string{"-l", "-c", shellScript(marker)}, marker)
	if err == nil {
		timer := time.NewTimer(r.loginWait)
		defer timer.Stop()
		select {
		case res := <-result:
			if path, cloud, ok := parseShellAnswer(res, marker); ok {
				entries := r.applyPath(append([]string{path}, r.knownDirs...))
				return shellSourceLogin, cloud, fmt.Sprintf("PATH from %s -l, known folders appended, %d entries", name, entries)
			}
		case <-timer.C:
		}
		stop()
	}
	entries := r.applyPath(r.knownDirs)
	return shellSourceFallback, nil, fmt.Sprintf("%s -l did not answer either; PATH from the known folders, %d entries", name, entries)
}

// awaitLate waits for the interactive shell that timed out, until lateLimit
// from began: an answer replaces PATH and the cloud variables; an exit
// without one or the limit ends the wait and keeps what the start found
// (cloud). Either way the page hears of it and the outcome settles.
func (r *shellEnvReader) awaitLate(st *shellEnvState, status ShellEnvStatus, cloud map[string]string,
	result <-chan shellResult, stop func(), marker string, began time.Time) {
	defer st.settle()
	timer := time.NewTimer(r.lateLimit - r.now().Sub(began))
	defer timer.Stop()
	status.Waiting = false
	select {
	case res := <-result:
		after := r.now().Sub(began).Round(100 * time.Millisecond)
		if path, lateCloud, ok := parseShellAnswer(res, marker); ok {
			entries := r.applyPath([]string{path})
			log.Printf("shellenv: %s -l -i answered late, after %s; PATH replaced, %d entries", status.Shell, after, entries)
			status.Source, status.Reason = shellSourceInteractive, ""
			st.set(status, lateCloud, true)
			return
		}
		stop()
		log.Printf("shellenv: %s -l -i ended without answering, after %s", status.Shell, after)
		status.Reason = shellReasonNoAnswer
	case <-timer.C:
		stop()
		log.Printf("shellenv: %s -l -i: no answer in %s; stopped", status.Shell, r.lateLimit)
	}
	st.set(status, cloud, true)
}

// applyPath sets PATH to lists, then the inherited PATH, then shellBasePATH,
// and returns the number of entries. A failed Setenv keeps the PATH there was.
func (r *shellEnvReader) applyPath(lists []string) int {
	merged := mergePATHs(append(append([]string{}, lists...), r.inherited, shellBasePATH)...)
	if err := r.setPath(merged); err != nil {
		log.Printf("shellenv: PATH not set: %v", err)
	}
	return len(filepath.SplitList(merged))
}

// shellReasonWords is reason for the log.
func shellReasonWords(reason string, waited time.Duration) string {
	if reason == shellReasonTimeout {
		return "timeout after " + waited.String()
	}
	return "no answer"
}

// shellScript prints, between two marker lines, PATH and the cloud variables
// the shell exports, and of the secret ones only NAME=set. /usr/bin/env and
// /usr/bin/awk by full path: a startup file may have broken PATH. Known limit:
// a system without /usr/bin/awk (NixOS, Guix) never answers, so PATH comes
// from the known folders and the banner blames the startup file. The awk
// program has no quote or backslash, so it reads the same in every shell of
// shellNames, fish included.
func shellScript(marker string) string {
	keep := strings.Join(append([]string{"PATH"}, cloudShellVars...), " ")
	secret := strings.Join(cloudShellPresenceVars, " ")
	program := `BEGIN { n = split("` + keep + `", k, " "); for (i = 1; i <= n; i++) keep[k[i]] = 1; ` +
		`n = split("` + secret + `", s, " "); for (i = 1; i <= n; i++) secret[s[i]] = 1 } ` +
		`{ at = index($0, "="); if (at < 2) next; name = substr($0, 1, at - 1); ` +
		`if (name in keep) print; else if ((name in secret) && at < length($0)) print name "=` + cloudShellPresent + `" }`
	return "printf '\\n%s\\n' " + marker + "; /usr/bin/env | /usr/bin/awk '" + program + "'; printf '\\n%s\\n' " + marker
}

// parseShellAnswer reads the NAME=value lines between the first two marker
// lines of an answered run: PATH, which must be there exactly once and not
// empty, and the cloud variables (a secret one only as cloudShellPresent).
// ok is false for anything else.
//
// Known limit: env prints a value with a newline over several lines, so a
// variable whose value holds a line "PATH=..." makes PATH appear twice (no
// answer), and one holding "AWS_PROFILE=..." overrides that name. Secrets
// still never leave the shell: only exact names are printed.
func parseShellAnswer(res shellResult, marker string) (path string, cloud map[string]string, ok bool) {
	if !res.answered {
		return "", nil, false
	}
	lines, found := markedLines(res.out, marker)
	if !found {
		return "", nil, false
	}
	wanted := map[string]bool{}
	for _, name := range cloudShellVars {
		wanted[name] = true
	}
	secret := map[string]bool{}
	for _, name := range cloudShellPresenceVars {
		secret[name] = true
	}
	paths := 0
	cloud = map[string]string{}
	for _, line := range lines {
		name, value, hasValue := strings.Cut(line, "=")
		switch {
		case !hasValue:
		case name == "PATH":
			paths++
			path = value
		case wanted[name]:
			cloud[name] = value
		case secret[name] && value != "":
			cloud[name] = cloudShellPresent
		}
	}
	if paths != 1 || strings.TrimSpace(path) == "" {
		return "", nil, false
	}
	return path, cloud, true
}

// markedLines are the lines between the first two marker lines, without a
// trailing \r; found is false without both.
func markedLines(out []byte, marker string) ([]string, bool) {
	var lines []string
	inside := false
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == marker {
			if inside {
				return lines, true
			}
			inside = true
			continue
		}
		if inside {
			lines = append(lines, line)
		}
	}
	return nil, false
}

// mergePATHs joins the PATH lists in order, each folder once: the first
// place wins. Empty and relative entries are dropped (a relative one would
// depend on the app's working directory).
func mergePATHs(lists ...string) string {
	seen := map[string]bool{}
	var merged []string
	for _, list := range lists {
		for _, dir := range filepath.SplitList(list) {
			dir = strings.TrimSpace(dir)
			if dir == "" || !filepath.IsAbs(dir) || seen[dir] {
				continue
			}
			seen[dir] = true
			merged = append(merged, dir)
		}
	}
	return strings.Join(merged, string(os.PathListSeparator))
}

// loginShell is $SHELL when it is one of shellNames, else the system's default.
func loginShell() string {
	shell := os.Getenv("SHELL")
	if filepath.IsAbs(shell) && shellNames[filepath.Base(shell)] {
		return shell
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/sh"
}

// shellStartupFile is the file an interactive login shell reads that most
// likely holds what went wrong, as the banner names it (~ for home).
func shellStartupFile(shell string, getenv func(string) string) string {
	home := getenv("HOME")
	var file string
	switch filepath.Base(shell) {
	case "zsh":
		dir := getenv("ZDOTDIR")
		if dir == "" {
			dir = home
		}
		file = filepath.Join(dir, ".zshrc")
	case "bash":
		file = filepath.Join(home, ".bashrc")
	case "fish":
		dir := getenv("XDG_CONFIG_HOME")
		if dir == "" {
			dir = filepath.Join(home, ".config")
		}
		file = filepath.Join(dir, "fish", "config.fish")
	default: // sh, dash, ksh: the file $ENV names, which .profile usually sets
		file = getenv("ENV")
		if file == "" {
			file = filepath.Join(home, ".profile")
		}
	}
	if home != "" && strings.HasPrefix(file, home+string(filepath.Separator)) {
		return "~" + strings.TrimPrefix(file, home)
	}
	return file
}

// shellMarker is a line no startup file prints.
func shellMarker() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "shell-env-" + hex.EncodeToString(b[:])
}

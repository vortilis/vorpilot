//go:build !windows

// shellenv_test.go — the read of the login shell without a real shell:
//   - the answer: markers, noise before, after and between runs, \r, no end
//     marker, PATH twice or empty, a secret only as "set";
//   - PATH lists merged: order, duplicates, empty and relative entries;
//   - the chain with a stand-in shell and short waits: an answer at once; a
//     timeout, then the login shell with the known folders; both failing; a
//     shell that does not start; a late answer replacing PATH and the cloud
//     variables, with the page told; no late answer within the limit;
//   - the wizard's wait for the final outcome;
//   - the startup file the banner names, and the shell chosen.
package backend

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// answer is what a shell that answered prints for path and vars.
func answer(marker, path string, vars ...string) []byte {
	lines := append([]string{"noise from .zshrc", "", marker, "PATH=" + path}, vars...)
	return []byte(strings.Join(append(lines, "", marker, "bye from .zlogout"), "\n") + "\n")
}

func TestParseShellAnswer(t *testing.T) {
	out := "Welcome!\nPATH=/before\nM\nPATH=/a:/b\nAWS_PROFILE=dev\r\nCLOUDSDK_CONFIG=/g\nNOTE=x\n" +
		"AWS_ACCESS_KEY_ID=set\nAWS_SESSION_TOKEN=\nM\nPATH=/after\nM\nPATH=/third\nM\n"
	path, cloud, ok := parseShellAnswer(shellResult{out: []byte(out), answered: true}, "M")
	want := map[string]string{"AWS_PROFILE": "dev", "CLOUDSDK_CONFIG": "/g", "AWS_ACCESS_KEY_ID": cloudShellPresent}
	if !ok || path != "/a:/b" || !reflect.DeepEqual(cloud, want) {
		t.Fatalf("got %q %v %v, want /a:/b and %v", path, cloud, ok, want)
	}

	refused := map[string]shellResult{
		"one marker":         {out: []byte("M\nPATH=/a\n"), answered: true},
		"no answer":          {out: []byte("M\nPATH=/a\nM\n"), answered: false},
		"PATH twice":         {out: []byte("M\nPATH=/a\nPATH=/b\nM\n"), answered: true},
		"empty PATH":         {out: []byte("M\nPATH=\nM\n"), answered: true},
		"no PATH":            {out: []byte("M\nAWS_PROFILE=dev\nM\n"), answered: true},
		"marker inside line": {out: []byte("xM\nPATH=/a\nMx\n"), answered: true},
	}
	for name, res := range refused {
		if _, _, ok := parseShellAnswer(res, "M"); ok {
			t.Errorf("%s: taken as an answer", name)
		}
	}
}

// A secret's value is never kept, even if a shell printed it.
func TestParseShellAnswer_SecretValue(t *testing.T) {
	_, cloud, ok := parseShellAnswer(shellResult{out: []byte("M\nPATH=/a\nAWS_SESSION_TOKEN=abc\nM\n"), answered: true}, "M")
	if !ok || cloud["AWS_SESSION_TOKEN"] != cloudShellPresent {
		t.Fatalf("cloud = %v", cloud)
	}
}

func TestShellScript_AsksForTheNames(t *testing.T) {
	script := shellScript("M")
	for _, name := range append(append([]string{"PATH"}, cloudShellVars...), cloudShellPresenceVars...) {
		if !strings.Contains(script, name) {
			t.Errorf("the script does not ask for %s", name)
		}
	}
	program := script[strings.Index(script, "awk '")+5 : strings.LastIndex(script, "'; printf")]
	if strings.ContainsAny(program, `'\`) {
		t.Errorf("the awk program has a quote or a backslash: %s", program)
	}
}

func TestMergePATHs(t *testing.T) {
	got := mergePATHs("/a:/b::relative", "/b:/c", "", "/a:/d: /e ")
	if got != "/a:/b:/c:/d:/e" {
		t.Fatalf("got %q", got)
	}
}

// fakeShell stands in for startShell: each mode ("-i" in the arguments or
// not) answers after its delay with what its reply gives, or never.
type fakeShell struct {
	mu       sync.Mutex
	started  []string
	stopped  map[string]bool
	startErr error
	replies  map[string]fakeReply
}

// fakeReply is how one mode answers: never without reply; at once without
// release; else when the test closes release.
type fakeReply struct {
	release chan struct{}
	reply   func(marker string) shellResult
}

func modeOf(args []string) string {
	if len(args) > 1 && args[1] == "-i" {
		return "interactive"
	}
	return "login"
}

func (f *fakeShell) start(_ string, args []string, marker string) (<-chan shellResult, func(), error) {
	if f.startErr != nil {
		return nil, nil, f.startErr
	}
	mode := modeOf(args)
	f.mu.Lock()
	f.started = append(f.started, mode)
	f.mu.Unlock()
	results := make(chan shellResult, 1)
	if r := f.replies[mode]; r.reply != nil {
		go func() {
			if r.release != nil {
				<-r.release
			}
			results <- r.reply(marker)
		}()
	}
	return results, func() {
		f.mu.Lock()
		f.stopped[mode] = true
		f.mu.Unlock()
	}, nil
}

func (f *fakeShell) wasStopped(mode string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped[mode]
}

func answers(path string, vars ...string) func(string) shellResult {
	return func(marker string) shellResult {
		return shellResult{out: answer(marker, path, vars...), answered: true}
	}
}

func exits(string) shellResult { return shellResult{out: []byte("bye\n")} }

// Waits of the test reader: long where an answer is expected, so a loaded
// machine cannot turn it into a timeout; short where the timeout is the point.
const (
	waitLong  = 5 * time.Second
	waitShort = 50 * time.Millisecond
)

// testReader reads with f, the given waits, inherited PATH /usr/bin and
// known folder /known; it records the PATH it sets.
func testReader(f *fakeShell, interactiveWait, loginWait, lateLimit time.Duration) (*shellEnvReader, *pathLog) {
	paths := &pathLog{}
	return &shellEnvReader{
		shell: "/bin/zsh", file: "~/.zshrc", start: f.start,
		interactiveWait: interactiveWait, loginWait: loginWait, lateLimit: lateLimit,
		inherited: "/usr/bin", knownDirs: []string{"/known"}, setPath: paths.set, now: time.Now,
	}, paths
}

// withBase is path as the read sets it: the system folders at its end.
func withBase(path string) string { return mergePATHs(path, shellBasePATH) }

type pathLog struct {
	mu   sync.Mutex
	last string
}

func (p *pathLog) set(path string) error {
	p.mu.Lock()
	p.last = path
	p.mu.Unlock()
	return nil
}

func (p *pathLog) get() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

// changes records what the page is told.
type changes struct {
	mu   sync.Mutex
	seen []ShellEnvStatus
}

func (c *changes) add(s ShellEnvStatus) {
	c.mu.Lock()
	c.seen = append(c.seen, s)
	c.mu.Unlock()
}

func (c *changes) all() []ShellEnvStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ShellEnvStatus(nil), c.seen...)
}

func newWatchedState() (*shellEnvState, *changes) {
	st, c := newShellEnvState(), &changes{}
	st.setOnChange(c.add)
	return st, c
}

func waitSettled(t *testing.T, st *shellEnvState) {
	t.Helper()
	select {
	case <-st.settled:
	case <-time.After(3 * time.Second):
		t.Fatal("the read never settled")
	}
}

func TestShellEnvRead_Answer(t *testing.T) {
	f := &fakeShell{stopped: map[string]bool{}, replies: map[string]fakeReply{
		"interactive": {reply: answers("/shell:/usr/bin", "AWS_PROFILE=dev")},
	}}
	r, paths := testReader(f, waitLong, waitLong, waitLong)
	st, seen := newWatchedState()
	r.read(st)
	waitSettled(t, st)
	want := ShellEnvStatus{Source: shellSourceInteractive, Shell: "zsh", File: "~/.zshrc", WaitedSeconds: 5}
	if got := st.Status(); got != want {
		t.Fatalf("status = %+v, want %+v", got, want)
	}
	if paths.get() != withBase("/shell:/usr/bin") {
		t.Errorf("PATH = %q: the shell's, then the inherited", paths.get())
	}
	if got := st.cloudVars(context.Background()); got["AWS_PROFILE"] != "dev" {
		t.Errorf("cloud = %v", got)
	}
	if len(f.started) != 1 || len(seen.all()) != 0 {
		t.Errorf("started %v, page told %v: one shell, nothing to tell", f.started, seen.all())
	}
}

func TestShellEnvRead_TimeoutThenLogin(t *testing.T) {
	f := &fakeShell{stopped: map[string]bool{}, replies: map[string]fakeReply{
		"login": {reply: answers("/login", "AWS_PROFILE=login")},
	}}
	r, paths := testReader(f, waitShort, waitLong, 300*time.Millisecond)
	st, seen := newWatchedState()
	r.read(st)
	got := st.Status()
	if got.Source != shellSourceLogin || got.Reason != shellReasonTimeout || !got.Waiting {
		t.Fatalf("status at start = %+v", got)
	}
	if paths.get() != withBase("/login:/known:/usr/bin") {
		t.Errorf("PATH = %q: login, known folders, inherited", paths.get())
	}
	waitSettled(t, st)
	if !f.wasStopped("interactive") {
		t.Error("the interactive shell was not stopped at the limit")
	}
	end := st.Status()
	if end.Source != shellSourceLogin || end.Reason != shellReasonTimeout || end.Waiting {
		t.Errorf("status after the limit = %+v", end)
	}
	if told := seen.all(); len(told) != 1 || told[0] != end {
		t.Errorf("page told %v, want the end of the wait once", told)
	}
	if paths.get() != withBase("/login:/known:/usr/bin") {
		t.Errorf("PATH changed without an answer: %q", paths.get())
	}
	if got := st.cloudVars(context.Background()); got["AWS_PROFILE"] != "login" {
		t.Errorf("cloud = %v: the login shell's", got)
	}
}

func TestShellEnvRead_BothFail(t *testing.T) {
	f := &fakeShell{stopped: map[string]bool{}, replies: map[string]fakeReply{
		"interactive": {reply: exits},
	}}
	r, paths := testReader(f, waitLong, waitShort, waitLong)
	st, seen := newWatchedState()
	r.read(st)
	waitSettled(t, st) // at once: nothing late to wait for
	got := st.Status()
	if got.Source != shellSourceFallback || got.Reason != shellReasonNoAnswer || got.Waiting {
		t.Fatalf("status = %+v", got)
	}
	if paths.get() != withBase("/known:/usr/bin") {
		t.Errorf("PATH = %q", paths.get())
	}
	if !f.wasStopped("interactive") || !f.wasStopped("login") {
		t.Errorf("stopped = %v: both sessions must go", f.stopped)
	}
	if st.cloudVars(context.Background()) != nil || len(seen.all()) != 0 {
		t.Error("no cloud variables and nothing to tell")
	}
}

func TestShellEnvRead_NotStarted(t *testing.T) {
	f := &fakeShell{stopped: map[string]bool{}, startErr: errNoShellForTest}
	r, paths := testReader(f, waitLong, waitLong, waitLong)
	st := newShellEnvState()
	r.read(st)
	waitSettled(t, st)
	if got := st.Status(); got.Source != shellSourceFallback || got.Reason != shellReasonNotStarted {
		t.Fatalf("status = %+v", got)
	}
	if paths.get() != withBase("/known:/usr/bin") {
		t.Errorf("PATH = %q", paths.get())
	}
}

func TestShellEnvRead_LateAnswer(t *testing.T) {
	release := make(chan struct{})
	f := &fakeShell{stopped: map[string]bool{}, replies: map[string]fakeReply{
		"interactive": {release: release, reply: answers("/late", "AWS_PROFILE=late")},
	}}
	r, paths := testReader(f, waitShort, waitShort, waitLong)
	st, seen := newWatchedState()
	r.read(st)
	if got := st.Status(); got.Source != shellSourceFallback || !got.Waiting {
		t.Fatalf("status at start = %+v", got)
	}
	// The wizard asks before the late answer: it gets the late one.
	asked := make(chan map[string]string, 1)
	go func() { asked <- st.cloudVars(context.Background()) }()
	close(release)
	if cloud := <-asked; cloud["AWS_PROFILE"] != "late" {
		t.Errorf("cloud = %v", cloud)
	}
	end := st.Status()
	want := ShellEnvStatus{Source: shellSourceInteractive, Shell: "zsh", File: "~/.zshrc", WaitedSeconds: 0}
	if end != want {
		t.Errorf("status = %+v, want %+v", end, want)
	}
	if paths.get() != withBase("/late:/usr/bin") {
		t.Errorf("PATH = %q: replaced by the shell's, then the inherited", paths.get())
	}
	if told := seen.all(); len(told) != 1 || told[0] != end {
		t.Errorf("page told %v", told)
	}
	if f.wasStopped("interactive") {
		t.Error("an answering shell was stopped (it gets SIGHUP on its answer)")
	}
}

func TestShellEnvRead_LateExitWithoutAnswer(t *testing.T) {
	release := make(chan struct{})
	f := &fakeShell{stopped: map[string]bool{}, replies: map[string]fakeReply{
		"interactive": {release: release, reply: exits},
	}}
	r, _ := testReader(f, waitShort, waitShort, waitLong)
	st, seen := newWatchedState()
	r.read(st)
	if got := st.Status(); got.Reason != shellReasonTimeout || !got.Waiting {
		t.Fatalf("status at start = %+v", got)
	}
	close(release)
	waitSettled(t, st)
	if !f.wasStopped("interactive") {
		t.Error("what its startup files left was not stopped")
	}
	if got := st.Status(); got.Reason != shellReasonNoAnswer || got.Waiting {
		t.Fatalf("status = %+v", got)
	}
	if len(seen.all()) != 1 {
		t.Errorf("page told %v", seen.all())
	}
}

func TestShellEnvState_CloudVarsWaitsOrGivesUp(t *testing.T) {
	st := newShellEnvState()
	if st.cloudVars(context.Background()) != nil {
		t.Fatal("a read never started must not be waited for")
	}
	st.set(ShellEnvStatus{Waiting: true}, map[string]string{"AWS_PROFILE": "early"}, false)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if got := st.cloudVars(ctx); got != nil {
		t.Fatalf("before the outcome is final: %v", got)
	}
	st.set(ShellEnvStatus{}, map[string]string{"AWS_PROFILE": "final"}, false)
	st.settle()
	if got := st.cloudVars(context.Background()); got["AWS_PROFILE"] != "final" {
		t.Fatalf("got %v", got)
	}
}

func TestShellStartupFile(t *testing.T) {
	env := map[string]string{"HOME": "/home/u"}
	getenv := func(name string) string { return env[name] }
	cases := []struct {
		shell, zdotdir, xdg, envFile, want string
	}{
		{shell: "/bin/zsh", want: "~/.zshrc"},
		{shell: "/bin/zsh", zdotdir: "/home/u/.config/zsh", want: "~/.config/zsh/.zshrc"},
		{shell: "/bin/zsh", zdotdir: "/etc/zsh", want: "/etc/zsh/.zshrc"},
		{shell: "/bin/bash", want: "~/.bashrc"},
		{shell: "/usr/local/bin/fish", want: "~/.config/fish/config.fish"},
		{shell: "/usr/local/bin/fish", xdg: "/xdg", want: "/xdg/fish/config.fish"},
		{shell: "/bin/sh", want: "~/.profile"},
		{shell: "/bin/dash", envFile: "/home/u/.shrc", want: "~/.shrc"},
	}
	for _, tc := range cases {
		env["ZDOTDIR"], env["XDG_CONFIG_HOME"], env["ENV"] = tc.zdotdir, tc.xdg, tc.envFile
		if got := shellStartupFile(tc.shell, getenv); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

func TestLoginShell(t *testing.T) {
	t.Setenv("SHELL", "/usr/local/bin/fish")
	if got := loginShell(); got != "/usr/local/bin/fish" {
		t.Errorf("fish: got %q", got)
	}
	t.Setenv("SHELL", "/bin/tcsh")
	if got := loginShell(); got == "/bin/tcsh" {
		t.Error("tcsh was used: its -l takes no other flag")
	}
	t.Setenv("SHELL", "zsh")
	if got := loginShell(); got == "zsh" {
		t.Error("a relative SHELL was used")
	}
}

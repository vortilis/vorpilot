// cloud_cli.go — runs the cloud CLIs (aws, gcloud, az, kubelogin) for the
// add-from-cloud wizard: no shell, a bounded time per kind of call, bounded
// output, and the whole process tree killed on cancel or timeout
// (cloud_cli_unix.go, cloud_cli_windows.go).
//
// The environment of a run is the app's own, plus the cloud configuration
// locations the user's login shell sets (cloud_shellenv.go) when the app lacks
// them, plus the variables that keep every CLI from prompting, plus what the
// call itself pins (a profile, a config directory). KUBECONFIG always names a
// file in the job's private directory: the app's own KUBECONFIG is the user's
// selection, and a CLI that writes a kubeconfig must never write there.
//
// The runner returns what the CLI printed and how it exited; telling a
// sign-in from a refusal is each provider's own (its classifier reads stderr,
// which comes back even on exit 0: gcloud warns of incomplete lists that way).
// Nothing a CLI prints is logged: it may carry account names or tokens.
//
// Arguments: a value that comes from a cloud (a profile, a project, a cluster
// name) is passed as one --flag=value argument, never on its own, so it
// cannot become a flag whatever it starts with. No argument may hold a
// character cmd.exe gives meaning to (& | < > ^ " % !) or a control
// character: gcloud and az are .cmd scripts on Windows, which cmd.exe parses
// again, and no profile, project or cluster name needs one.
package backend

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"
)

// cloudCallKind decides how long a call may run.
type cloudCallKind int

const (
	cloudCallList        cloudCallKind = iota // a list or a check
	cloudCallScopes                           // the list of an identity's scopes, which may be long
	cloudCallCredentials                      // a cluster's kubeconfig entry
	cloudCallSignIn                           // an interactive sign-in in the browser
)

// Default bounds of a run. A sign-in waits for the person in the browser; the
// projects of an organisation come in pages, a few hundred per second.
const (
	cloudListTimeout        = 30 * time.Second
	cloudScopesTimeout      = 2 * time.Minute
	cloudCredentialsTimeout = 2 * time.Minute
	cloudSignInTimeout      = 5 * time.Minute
	cloudStdoutLimit        = 8 << 20
	cloudStderrLimit        = 64 << 10
	// cloudWaitDelay bounds the wait for a child that keeps the output open
	// after the CLI itself exited.
	cloudWaitDelay = 2 * time.Second
)

// cloudNonInteractive keeps every CLI from prompting or paging: a run has no
// terminal, and a prompt would only wait for its timeout.
var cloudNonInteractive = []string{
	"AWS_PAGER=",
	"AWS_CLI_AUTO_PROMPT=off",
	"CLOUDSDK_CORE_DISABLE_PROMPTS=1",
	"CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=1",
	"AZURE_CORE_ONLY_SHOW_ERRORS=1",
	"AZURE_CORE_NO_COLOR=1",
}

// Runner failures; a CLI that ran and exited non-zero is not one (cloudResult.ExitCode).
var (
	errCloudNotInstalled    = errors.New("the command is not installed")
	errCloudTimeout         = errors.New("the command timed out")
	errCloudCancelled       = errors.New("cancelled")
	errCloudOutputTooLarge  = errors.New("the command printed more than expected")
	errCloudNoPrivateConfig = errors.New("a cloud command needs its own KUBECONFIG")
	errCloudArgument        = errors.New("a name holds a character VorPilot does not pass to a command")
)

// cloudArgUnsafe are the characters no argument may hold (file comment).
const cloudArgUnsafe = "&|<>^\"%!"

// checkCloudArgs refuses an argument with a character cmd.exe would act on
// or a control character.
func checkCloudArgs(args []string) error {
	for _, arg := range args {
		if strings.ContainsAny(arg, cloudArgUnsafe) || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
			return errCloudArgument
		}
	}
	return nil
}

// cloudCall is one run of a CLI.
type cloudCall struct {
	// Tool is the command: a name looked up in PATH, or an absolute path.
	Tool string
	Args []string
	// Env are KEY=VALUE pairs the call pins; they win over everything else.
	Env []string
	// Kubeconfig is the run's KUBECONFIG, a file in the job's private directory.
	Kubeconfig string
	Kind       cloudCallKind
	// AppEnv runs the call in the app's own environment, without the shell's
	// cloud locations: as Scout runs an exec plugin (a cluster's sign-in,
	// cloud_context_signin.go, must land where the plugin reads it).
	AppEnv bool
}

// cloudResult is what a run printed and how it exited.
type cloudResult struct {
	Stdout   []byte
	Stderr   string // at most the runner's stderr limit
	ExitCode int
}

// cloudRunner runs CLI calls. Its zero value is not usable: newCloudRunner.
type cloudRunner struct {
	lookPath func(string) (string, error)
	// baseEnv is the environment a run starts from: the app's, with the
	// cloud locations from the login shell the app lacks.
	baseEnv func(context.Context) []string
	// appEnv is the app's environment alone, for a call with AppEnv; nil is os.Environ.
	appEnv      func() []string
	timeouts    map[cloudCallKind]time.Duration
	stdoutLimit int
	stderrLimit int
	waitDelay   time.Duration
}

// newCloudRunner returns a runner over the app's PATH and environment, with
// the shell's cloud locations from shell.
func newCloudRunner(shell *cloudShellEnv) *cloudRunner {
	return &cloudRunner{
		lookPath: exec.LookPath,
		baseEnv: func(ctx context.Context) []string {
			return withCloudLocations(os.Environ(), shell.values(ctx))
		},
		timeouts: map[cloudCallKind]time.Duration{
			cloudCallList:        cloudListTimeout,
			cloudCallScopes:      cloudScopesTimeout,
			cloudCallCredentials: cloudCredentialsTimeout,
			cloudCallSignIn:      cloudSignInTimeout,
		},
		stdoutLimit: cloudStdoutLimit,
		stderrLimit: cloudStderrLimit,
		waitDelay:   cloudWaitDelay,
	}
}

// run runs call and returns its output. The error is one of the runner's
// failures (errors.Is); a CLI that exits non-zero returns its code and no error.
func (r *cloudRunner) run(ctx context.Context, call cloudCall) (cloudResult, error) {
	if call.Kubeconfig == "" {
		return cloudResult{}, errCloudNoPrivateConfig
	}
	if err := checkCloudArgs(call.Args); err != nil {
		return cloudResult{}, err
	}
	// The read of the login shell at the start sets PATH and the shell's cloud
	// locations, and may still wait for a late answer: wait for its end on the
	// caller's context, before the tool is looked up (PATH) and outside the
	// run's own bound (a slow startup file is not the CLI timing out).
	base := r.envOf(ctx, call)
	if ctx.Err() != nil {
		return cloudResult{}, errCloudCancelled
	}
	bin, err := r.lookPath(call.Tool)
	if err != nil {
		return cloudResult{}, errCloudNotInstalled
	}
	runCtx, cancel := context.WithTimeout(ctx, r.timeouts[call.Kind])
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, call.Args...)
	cmd.Env = cloudRunEnv(base, call)
	stdout := &cappedBuffer{limit: r.stdoutLimit}
	stderr := &cappedBuffer{limit: r.stderrLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = r.waitDelay
	process, err := startCloudProcess(cmd)
	if err != nil {
		return cloudResult{}, err
	}
	waitErr := cmd.Wait()
	exitCode := cmd.ProcessState.ExitCode()
	// A sign-in that succeeded keeps what it started (the browser it opened,
	// which may hold the output open: the wait then ends by its delay);
	// everything else takes its leftovers down with it.
	completed := waitErr == nil || errors.Is(waitErr, exec.ErrWaitDelay)
	process.finish(call.Kind == cloudCallSignIn && exitCode == 0 && completed && runCtx.Err() == nil)
	result := cloudResult{Stdout: stdout.bytes(), Stderr: string(stderr.bytes()), ExitCode: exitCode}
	return result, r.runError(ctx, runCtx, waitErr, stdout)
}

// envOf is the environment call starts from: the app's with the shell's cloud
// locations, or with AppEnv the app's alone. Either way it waits for the read
// of the login shell to end (baseEnv), as that read also sets the app's PATH.
func (r *cloudRunner) envOf(ctx context.Context, call cloudCall) []string {
	base := r.baseEnv(ctx)
	switch {
	case !call.AppEnv:
		return base
	case r.appEnv != nil:
		return r.appEnv()
	}
	return os.Environ()
}

// runError tells why a run did not complete, nil when it did (whatever its code).
func (r *cloudRunner) runError(ctx, runCtx context.Context, waitErr error, stdout *cappedBuffer) error {
	switch {
	case ctx.Err() != nil:
		return errCloudCancelled
	case runCtx.Err() != nil:
		return errCloudTimeout
	case stdout.overflow:
		return errCloudOutputTooLarge
	}
	var exitErr *exec.ExitError
	if waitErr == nil || errors.As(waitErr, &exitErr) || errors.Is(waitErr, exec.ErrWaitDelay) {
		return nil
	}
	return waitErr
}

// cloudRunEnv builds a run's environment: base without KUBECONFIG, then the
// non-interactive settings, then what the call pins, then its KUBECONFIG; a
// later setting of a name replaces an earlier one.
func cloudRunEnv(base []string, call cloudCall) []string {
	env := newEnvList(base)
	env.unset("KUBECONFIG")
	env.setAll(cloudNonInteractive)
	env.setAll(call.Env)
	env.set("KUBECONFIG", call.Kubeconfig)
	return env.pairs()
}

// withCloudLocations adds to base the shell's cloud locations it does not set.
func withCloudLocations(base []string, shell map[string]string) []string {
	env := newEnvList(base)
	for _, name := range cloudLocationVars {
		if value, ok := shell[name]; ok && value != "" && !env.has(name) {
			env.set(name, value)
		}
	}
	return env.pairs()
}

// envList is an environment in order, names compared as the OS compares
// them (case-insensitively on Windows).
type envList struct {
	names  []string
	values map[string]string // by key
}

func newEnvList(pairs []string) *envList {
	env := &envList{values: map[string]string{}}
	env.setAll(pairs)
	return env
}

func envKey(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

func (e *envList) setAll(pairs []string) {
	for _, pair := range pairs {
		if name, value, ok := strings.Cut(pair, "="); ok && name != "" {
			e.set(name, value)
		}
	}
}

func (e *envList) set(name, value string) {
	key := envKey(name)
	if _, ok := e.values[key]; !ok {
		e.names = append(e.names, name)
	}
	e.values[key] = value
}

func (e *envList) has(name string) bool {
	_, ok := e.values[envKey(name)]
	return ok
}

// get is name's value, "" when unset.
func (e *envList) get(name string) string {
	return e.values[envKey(name)]
}

func (e *envList) unset(name string) {
	key := envKey(name)
	delete(e.values, key)
	kept := e.names[:0]
	for _, n := range e.names {
		if envKey(n) != key {
			kept = append(kept, n)
		}
	}
	e.names = kept
}

func (e *envList) pairs() []string {
	out := make([]string, 0, len(e.names))
	for _, name := range e.names {
		out = append(out, name+"="+e.values[envKey(name)])
	}
	return out
}

// cappedBuffer keeps at most limit bytes of what is written and notes the overflow.
type cappedBuffer struct {
	limit    int
	data     []byte
	overflow bool
}

// Write never fails: a CLI must not die of a full pipe.
func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.limit - len(b.data)
	if len(p) > room {
		b.overflow = true
		if room > 0 {
			b.data = append(b.data, p[:room]...)
		}
		return len(p), nil
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *cappedBuffer) bytes() []byte { return b.data }

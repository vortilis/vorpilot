// kubeconfig_view_exec.go — what the kubeconfig page shows of a user's exec
// credential plugin: the command and whether it is found, its arguments with
// secrets masked, the names (not values) of its environment, and whether it
// signs in silently or may open a browser.
//
// Arguments are the one place a plugin's secret is printed in plain text
// (kubelogin's --oidc-client-secret, azure's --client-secret). A flag whose
// name speaks of a secret has its value masked in both forms (--f=v, --f v —
// the next argument whatever it starts with: flag parsers take "-x…" as the
// value too); a value shaped like a JWT, a header with a bearer token, or
// anything shaped like a script or JSON (spaces, quotes, braces, pipes,
// substitutions — a plugin's own flags need none of them) is masked wherever
// it stands; and a shell, an interpreter or a printing tool as the command
// shows no argument at all: its script may hold anything, a token included.
package backend

import (
	"fmt"
	"os/exec"
	"strings"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// hiddenArgValue stands for a masked argument value.
const hiddenArgValue = "<hidden>"

// supportedExecAPIVersions are the exec credential versions the exec
// authenticator accepts (internal/kubernetes/execfork, apiVersions).
var supportedExecAPIVersions = map[string]bool{
	"client.authentication.k8s.io/v1":      true,
	"client.authentication.k8s.io/v1beta1": true,
}

// scriptCommands run or print a script given in their arguments: none of
// those is shown. scriptCommandPrefixes cover versioned names (python3.12,
// pwsh-preview).
var (
	scriptCommands = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "busybox": true,
		"cmd": true, "powershell": true, "wsl": true, "osascript": true,
		"echo": true, "printf": true, "env": true, "jq": true, "awk": true, "deno": true, "bun": true,
	}
	scriptCommandPrefixes = []string{"python", "node", "pwsh", "ruby", "perl", "php"}
)

// secretNameParts mark a flag whose value is a secret wherever they appear in
// its name; secretNameWords only as a whole word of it (pass, but not
// passthrough; key, but not keyring).
var (
	secretNameParts = []string{
		"token", "secret", "password", "passwd", "passphrase", "credential", "bearer", "apikey",
		"cookie", "assertion", "signature",
	}
	secretNameWords = map[string]bool{"pass": true, "pwd": true, "auth": true, "key": true, "pat": true, "otp": true, "pin": true}
)

// KubeconfigViewExec is a user's exec credential plugin.
type KubeconfigViewExec struct {
	Command    string `json:"command"`
	APIVersion string `json:"apiVersion"`
	// Args with secret values replaced by hiddenArgValue; empty when every
	// argument is hidden (HiddenArgs counts them).
	Args       []string `json:"args"`
	HiddenArgs int      `json:"hiddenArgs"`
	// Env are the names of the variables the plugin gets; values are not shown.
	Env         []string `json:"env"`
	InstallHint string   `json:"installHint"`
	// Path is where the command was found on PATH; "" when it was not.
	Path string `json:"path"`
	// Interaction: "silent" (returns a token without asking), "interactive"
	// (prompts or opens a browser) or "unknown" (may do either).
	Interaction string `json:"interaction"`
	// CloudSignIn is the cloud whose CLI signs this plugin in on the Desktop
	// (CloudSignInContext): "aws", "gcp", or "" for none.
	CloudSignIn string `json:"cloudSignIn"`
}

// describeExec summarises e and returns its problems.
func describeExec(e *clientcmdapi.ExecConfig) (KubeconfigViewExec, []credentialIssue) {
	args, hidden := maskExecArgs(e.Command, e.Args)
	view := KubeconfigViewExec{
		Command:     e.Command,
		APIVersion:  e.APIVersion,
		Args:        args,
		HiddenArgs:  hidden,
		Env:         make([]string, 0, len(e.Env)),
		InstallHint: e.InstallHint,
		Interaction: execInteraction(e),
		CloudSignIn: execCloudProvider(e),
	}
	for _, variable := range e.Env {
		view.Env = append(view.Env, variable.Name)
	}
	var issues []credentialIssue
	if !supportedExecAPIVersions[e.APIVersion] {
		issues = append(issues, credentialIssue{problemError, "exec-api-version", fmt.Sprintf(
			"exec apiVersion %q is not supported: use client.authentication.k8s.io/v1 or v1beta1.", e.APIVersion)})
	}
	if e.Command == "" {
		return view, append(issues, credentialIssue{problemError, "exec-command-empty", "exec plugin has no command."})
	}
	// LookPath, as the plugin's start does: on Windows it honours PATHEXT, on
	// Unix the execute bit. PATH is the login shell's (ReadShellEnv at start).
	path, err := exec.LookPath(e.Command)
	if err != nil {
		return view, append(issues, credentialIssue{problemError, "exec-not-found", fmt.Sprintf("exec command %q is not found.", e.Command)})
	}
	view.Path = path
	return view, issues
}

// execInteraction names the plugin's class (kubernetes.ClassifyExecPlugin).
func execInteraction(e *clientcmdapi.ExecConfig) string {
	switch kubernetes.ClassifyExecPlugin(e) {
	case kubernetes.Silent:
		return "silent"
	case kubernetes.LikelyInteractive:
		return "interactive"
	default:
		return "unknown"
	}
}

// maskExecArgs returns args with secret values masked and the number of
// arguments hidden whole (all of them for a script command).
func maskExecArgs(command string, args []string) ([]string, int) {
	if isScriptCommand(commandBase(command)) {
		return []string{}, len(args)
	}
	shown := make([]string, 0, len(args))
	maskNext := false
	for _, arg := range args {
		if maskNext {
			// The value of a secret flag, whatever it starts with.
			shown = append(shown, hiddenArgValue)
			maskNext = false
			continue
		}
		var masked string
		masked, maskNext = maskArg(arg)
		shown = append(shown, masked)
	}
	return shown, 0
}

// maskArg returns one argument as shown, and whether the next argument is
// this flag's secret value.
func maskArg(arg string) (string, bool) {
	name, value, hasValue := strings.Cut(arg, "=")
	isFlag := strings.HasPrefix(arg, "-")
	switch {
	case isFlag && secretFlagName(name) && hasValue:
		return name + "=" + hiddenArgValue, false
	case isFlag && secretFlagName(name):
		return arg, true
	case isFlag && hasValue && secretValue(value):
		return name + "=" + hiddenArgValue, false
	case secretValue(arg):
		return hiddenArgValue, false
	}
	return arg, false
}

// secretValue reports a value that may carry a secret whatever flag it
// belongs to: a JWT, an Authorization header, or a script or JSON.
func secretValue(value string) bool {
	if looksLikeJWT(value) || strings.ContainsAny(value, " \t\r\n{}\"'`;|") || strings.Contains(value, "$(") {
		return true
	}
	lower := strings.ToLower(value)
	return strings.Contains(lower, "bearer") || strings.Contains(lower, "authorization")
}

// isScriptCommand reports a command whose arguments are a script.
func isScriptCommand(base string) bool {
	if scriptCommands[base] {
		return true
	}
	for _, prefix := range scriptCommandPrefixes {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}

// commandBase is the command's file name, lower case, without .exe, whatever
// the separator of its path.
func commandBase(command string) string {
	base := command[strings.LastIndexAny(command, `/\`)+1:]
	return strings.TrimSuffix(strings.ToLower(base), ".exe")
}

// secretFlagName reports whether a flag's name speaks of a secret.
func secretFlagName(flag string) bool {
	name := strings.ToLower(strings.TrimLeft(flag, "-"))
	for _, part := range secretNameParts {
		if strings.Contains(name, part) {
			return true
		}
	}
	for _, word := range strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == '.' }) {
		if secretNameWords[word] {
			return true
		}
	}
	return false
}

// looksLikeJWT reports whether s has the shape of a JWT (header.payload.signature,
// the header base64 of '{"').
func looksLikeJWT(s string) bool {
	return strings.HasPrefix(s, "eyJ") && strings.Count(s, ".") == 2 && len(s) > 20
}

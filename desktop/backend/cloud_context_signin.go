// cloud_context_signin.go — a cluster's sign-in from its page (Desktop): a
// context whose exec plugin is a cloud's own (`aws eks get-token`,
// gke-gcloud-auth-plugin without application default credentials) signs in
// through that cloud's CLI as the wizard does, one sign-in at a time and
// cancelled by the same call.
//
// The identity is the one the plugin acts as: the wizard's marker on the
// user entry, else the plugin's --profile or --account, else (AWS) the
// entry's AWS_PROFILE, else the CLI's default one. The sign-in runs where the
// plugin does: in the app's own environment (Scout runs a plugin in it, not
// in the login shell's), with the entry's variables that point the CLI at
// its configuration or account on top. All of it is read here, in Go, from
// the files as they are: the page's model hides the values of a plugin's
// variables.
//
// The sign-in answers the contexts in effect that sign in as the same
// identity, so the page checks them all again. Before offering it, the page
// asks for the identity's state (signInStateOf): how it signs in — only an
// AWS SSO profile or a person's Google account in the browser; a profile
// with keys or a role, and a service account, get other steps — and whether
// its cloud session holds now (the wizard's sign-in check). A cluster that
// rejects an identity whose session holds is not waiting for a sign-in: it
// does not let the identity in, which Scout's "sign-in expired" does not tell.
package backend

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// How an identity signs in (cloudProvider.signInKind): only in the browser
// does signIn do it.
const (
	cloudSignInBrowser = "browser" // an AWS SSO profile, a person's Google account
	cloudSignInKeys    = "keys"    // an AWS profile with keys or a role
	cloudSignInService = "service" // a Google service account, with its key
)

// Whether an identity's cloud session holds (CloudSignInState.Session).
const (
	cloudSessionValid   = "valid"   // the sign-in check passed
	cloudSessionExpired = "expired" // the check asks for a sign-in
	cloudSessionUnknown = "unknown" // the check could not tell (network, the CLI)
)

// CloudSignInState is a context's identity as its cluster page reads it:
// how it signs in (cloudSignInBrowser and the others), its cloud session,
// and, when the session holds, what a cluster maps it as (cloudProvider.principal).
type CloudSignInState struct {
	Kind          string `json:"kind"`
	Session       string `json:"session"`
	Principal     string `json:"principal"`
	PrincipalKind string `json:"principalKind"`
}

// cloudSignInStateTTL is how long an identity's state stands: the pages of
// several clusters of one identity ask at once, and reading it takes a CLI
// run or more. Short, since a sign-in made in a terminal changes it; a
// sign-in from here forgets it at once.
const cloudSignInStateTTL = 20 * time.Second

// cloudSignInStateRead is an identity's state as read at.
type cloudSignInStateRead struct {
	state CloudSignInState
	at    time.Time
}

// errCloudNoContextSignIn refuses a context whose sign-in is not a cloud CLI's.
var errCloudNoContextSignIn = &cloudError{
	Class: "no-cloud-sign-in", Message: "this context does not sign in through a cloud's CLI: sign in as How to fix says",
}

// cloudSignInEnvNames are, by cloud, a plugin's variables that pick the
// CLI's configuration or account; the sign-in gets them too.
var cloudSignInEnvNames = map[string]map[string]bool{
	awsProvider: {"AWS_CONFIG_FILE": true, "AWS_SHARED_CREDENTIALS_FILE": true},
	gcpProvider: {"CLOUDSDK_CONFIG": true, "CLOUDSDK_ACTIVE_CONFIG_NAME": true, "CLOUDSDK_CORE_ACCOUNT": true},
}

// cloudSignInTarget is who a user entry's plugin signs in as.
type cloudSignInTarget struct {
	provider string
	// identity is "" when the entry names none: the CLI's default then.
	identity string
	// env are the entry's cloudSignInEnvNames, KEY=VALUE, sorted.
	env []string
}

func (t cloudSignInTarget) same(other cloudSignInTarget) bool {
	return t.provider == other.provider && t.identity == other.identity && slices.Equal(t.env, other.env)
}

// key is the target as one string, for the kinds read.
func (t cloudSignInTarget) key() string {
	return t.provider + "\n" + t.identity + "\n" + strings.Join(t.env, "\n")
}

// execCloudProvider is the cloud whose CLI signs in for e's plugin; "" for none.
func execCloudProvider(e *clientcmdapi.ExecConfig) string {
	if e == nil {
		return ""
	}
	switch pluginBase(e.Command) {
	case awsTool:
		for i := 0; i+1 < len(e.Args); i++ {
			if e.Args[i] == "eks" && e.Args[i+1] == "get-token" {
				return awsProvider
			}
		}
	case gkePlugin:
		// Application default credentials sign in otherwise (gcloud auth
		// application-default login), which How to fix says.
		if !slices.ContainsFunc(e.Args, usesADC) {
			return gcpProvider
		}
	}
	return ""
}

// usesADC is the GKE plugin's flag for application default credentials, set.
func usesADC(arg string) bool {
	const flag = "--use_application_default_credentials"
	value, found := strings.CutPrefix(arg, flag)
	return found && (value == "" || strings.EqualFold(value, "=true"))
}

// execFlagValue is the value of flag in args, as --flag=v or --flag v; "" for none.
func execFlagValue(args []string, flag string) string {
	for i, arg := range args {
		if v, ok := strings.CutPrefix(arg, flag+"="); ok {
			return v
		}
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// cloudSignInTargetOf is who user's plugin signs in as; false when it is not a cloud CLI's.
func cloudSignInTargetOf(user *clientcmdapi.AuthInfo) (cloudSignInTarget, bool) {
	if user == nil {
		return cloudSignInTarget{}, false
	}
	provider := execCloudProvider(user.Exec)
	if provider == "" {
		return cloudSignInTarget{}, false
	}
	target := cloudSignInTarget{provider: provider}
	if marker, ok := readCloudMarker(user.Extensions); ok && marker.Provider == provider {
		target.identity = marker.Identity
	}
	flag := "--profile"
	if provider == gcpProvider {
		flag = "--account"
	}
	if target.identity == "" {
		target.identity = execFlagValue(user.Exec.Args, flag)
	}
	for _, variable := range user.Exec.Env {
		switch {
		case provider == awsProvider && variable.Name == "AWS_PROFILE" && target.identity == "":
			target.identity = variable.Value
		case cloudSignInEnvNames[provider][variable.Name] && variable.Value != "":
			target.env = append(target.env, variable.Name+"="+variable.Value)
		}
	}
	sort.Strings(target.env)
	return target, true
}

// cloudSignInTargets are the sign-in targets of the contexts in effect, by name.
func cloudSignInTargets(set *kubeconfigEditSet) map[string]cloudSignInTarget {
	users := map[string]*clientcmdapi.AuthInfo{}
	for _, user := range set.view.Users {
		if user.ShadowedBy != "" {
			continue
		}
		if source := set.source(user.File); source != nil && source.config != nil {
			users[user.Name] = source.config.AuthInfos[user.Name]
		}
	}
	targets := map[string]cloudSignInTarget{}
	for _, c := range set.view.Contexts {
		if c.ShadowedBy != "" || c.User == "" {
			continue
		}
		if target, ok := cloudSignInTargetOf(users[c.User]); ok {
			targets[c.Name] = target
		}
	}
	return targets
}

// withPluginEnv is call run as Scout runs the plugin: in the app's own
// environment (cloudCall.AppEnv), with env pinned under the call's own.
func withPluginEnv(call cloudCaller, env []string) cloudCaller {
	return func(ctx context.Context, c cloudCall) (cloudResult, error) {
		c.AppEnv = true
		c.Env = append(slices.Clone(env), c.Env...)
		return call(ctx, c)
	}
}

// targetIdentity is target's identity, the CLI's default one when the entry
// names none; call runs as the plugin does (withPluginEnv).
func targetIdentity(ctx context.Context, p cloudProvider, call cloudCaller, target cloudSignInTarget) (string, error) {
	if target.identity != "" {
		return target.identity, nil
	}
	return p.defaultIdentity(ctx, call)
}

// signInStateOf is the state of the identity context's plugin acts as, read
// at most once a cloudSignInStateTTL.
func (s *cloudService) signInStateOf(name string) (CloudSignInState, error) {
	target, ok := cloudSignInTargets(readKubeconfigEditSet(s.editor.paths(), s.now()))[name]
	if !ok {
		return CloudSignInState{}, errCloudNoContextSignIn
	}
	p, err := s.provider(target.provider)
	if err != nil {
		return CloudSignInState{}, err
	}
	s.mu.Lock()
	read, known := s.signInStates[target.key()]
	s.mu.Unlock()
	if known && s.now().Sub(read.at) < cloudSignInStateTTL {
		return read.state, nil
	}
	var state CloudSignInState
	err = s.withScratch(target.provider, func(call cloudCaller) error {
		call = withPluginEnv(call, target.env)
		identity, err := targetIdentity(s.ctx, p, call, target)
		if err != nil {
			return err
		}
		if state.Kind, err = p.signInKind(s.ctx, call, identity); err != nil {
			return err
		}
		state.Session = cloudSession(p.checkSignIn(s.ctx, call, identity))
		if state.Session == cloudSessionValid {
			state.Principal, state.PrincipalKind = p.principal(identity)
		}
		return nil
	})
	if err != nil {
		return CloudSignInState{}, err
	}
	s.mu.Lock()
	if s.signInStates == nil {
		s.signInStates = map[string]cloudSignInStateRead{}
	}
	s.signInStates[target.key()] = cloudSignInStateRead{state: state, at: s.now()}
	s.mu.Unlock()
	return state, nil
}

// cloudSession reads a sign-in check's outcome: passed (a notice too: the
// check passed with something to say, such as an AWS profile's region not
// enabled for its account), asks for a sign-in, or anything else (a network
// or CLI failure tells nothing of the session).
func cloudSession(checked error) string {
	var notice *cloudNotice
	if checked == nil || errors.As(checked, &notice) {
		return cloudSessionValid
	}
	if class, _ := classifyError(checked); class == cloudClassSignIn {
		return cloudSessionExpired
	}
	return cloudSessionUnknown
}

// signInContext signs in the identity context's plugin acts as, and returns
// the contexts in effect that act as it too (context among them), by name.
func (s *cloudService) signInContext(name string) ([]string, error) {
	targets := cloudSignInTargets(readKubeconfigEditSet(s.editor.paths(), s.now()))
	target, ok := targets[name]
	if !ok {
		return nil, errCloudNoContextSignIn
	}
	err := s.runSignIn(target.provider, func(ctx context.Context, p cloudProvider, call cloudCaller) error {
		call = withPluginEnv(call, target.env)
		identity, err := targetIdentity(ctx, p, call, target)
		if err != nil {
			return err
		}
		return p.signIn(ctx, call, identity)
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	delete(s.signInStates, target.key()) // its session holds now: read it again
	s.mu.Unlock()
	var served []string
	for other, t := range targets {
		if t.same(target) {
			served = append(served, other)
		}
	}
	sort.Strings(served)
	return served, nil
}

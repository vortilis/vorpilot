// cloud_provider.go — what the add-from-cloud wizard needs of a cloud: its
// tools, the identities a user is signed in as, the scopes an identity sees
// (regions, projects, subscriptions), the clusters of a scope, and a cluster's
// kubeconfig entry, written by the cloud's own CLI into a private file.
//
// Each provider is one implementation of cloudProvider over its CLI
// (cloudCaller runs the calls within the process limits). The wizard's job
// (cloud_job.go) drives them; nothing here decides how entries are named or
// written (cloud_entries.go, kubeconfig_edit_cloud.go).
//
// Errors a provider returns are told by class: a cloudError, or one of the
// runner's failures. The message is for the person and never quotes what the
// CLI printed beyond one line of its error. A unit that succeeded with
// something to say (an entry that will break when the CLI is upgraded) ends
// with a cloudNotice: done, with a class and a message.
package backend

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/sync/semaphore"
)

// CloudTool is one command a provider needs.
type CloudTool struct {
	Name    string `json:"name"`
	Found   bool   `json:"found"`
	Version string `json:"version"`
	// Hint says how to install it when it is not found.
	Hint string `json:"hint"`
	// Warning says what goes wrong with the tool as found: it works, but the
	// entries will need care; or it is a version the wizard cannot use (the
	// provider is then not ready). "" for nothing.
	Warning string `json:"warning"`
}

// CloudProviderInfo is a provider as the wizard's first step shows it.
type CloudProviderInfo struct {
	Provider string      `json:"provider"`
	Label    string      `json:"label"`
	Tools    []CloudTool `json:"tools"`
	// Ready: every tool is found, in a version the wizard can use.
	Ready bool `json:"ready"`
}

// CloudIdentity is who a provider's CLI can act as: an AWS profile, a gcloud
// account, an az configuration directory.
type CloudIdentity struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// SignInGroup names identities one sign-in serves (an AWS SSO session); "" for none.
	SignInGroup string `json:"signInGroup"`
	// Default: the identity the user's shell or CLI uses when none is named.
	Default bool `json:"default"`
	// Kind is "user" (signs in in the browser) or "service" (signs in outside
	// the wizard: with a key, an AWS role over keys, a credential_process).
	Kind string `json:"kind"`
	// Notes are what the CLI's configuration changes about it, for the person
	// (it acts as another account, it goes through a proxy).
	Notes []string `json:"notes"`
}

// CloudIdentities are a provider's identities, and its notes on what it
// does not list (keys the shell exports without an AWS profile).
type CloudIdentities struct {
	Identities []CloudIdentity `json:"identities"`
	Notes      []string        `json:"notes"`
}

// Identity kinds.
const (
	cloudIdentityUser    = "user"
	cloudIdentityService = "service"
)

// CloudScope is where an identity's clusters are listed: a region, a project,
// a subscription.
type CloudScope struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
	// Default: the scope the identity's CLI uses when none is named (an AWS
	// profile's region); the wizard chooses it first.
	Default bool `json:"default"`
}

// CloudCluster is a cluster a provider listed.
type CloudCluster struct {
	// Key is unique within a job: provider, identity and the cluster's id (the
	// same cluster seen through two identities is two choices, each pinned to
	// its own). The service sets it; a provider leaves it empty.
	Key      string `json:"key"`
	Provider string `json:"provider"`
	Identity string `json:"identity"`
	Scope    string `json:"scope"`
	Region   string `json:"region"`
	Name     string `json:"name"`
	// Account is the account part of the entries' default name: the AWS
	// profile, the GCP project, the Azure subscription's name.
	Account string `json:"account"`
	// ID is the cluster's id as the provider names it, normalised (an ARN, a
	// projects/…/clusters/… path, an ARM id in lower case).
	ID      string `json:"id"`
	Server  string `json:"server"`
	Version string `json:"version"`
	Status  string `json:"status"`
	// PrivateOnly: the API endpoint its entry would name is reachable only
	// from the cloud's network.
	PrivateOnly bool `json:"privateOnly"`
	// NotReady: it is being made or has failed and has no usable endpoint;
	// it cannot be written.
	NotReady bool `json:"notReady"`
	// StaticCredentials: its kubeconfig entry would hold a secret, written
	// only with the person's consent.
	StaticCredentials bool `json:"staticCredentials"`
	// Added: the kubeconfig files hold it already — "marker" (written by the
	// wizard for this identity) or "server" (same API address, written by
	// anything, for any identity); "" when not.
	Added string `json:"added"`
	// Ignored: the person ignores it (cloud_settings.go); the service sets it.
	Ignored bool `json:"ignored"`
	// NeedsNewerTool is the CLI version its entry needs and this machine's
	// lacks ("gcloud 496.0.0"); "" when none. It cannot be chosen.
	NeedsNewerTool string `json:"needsNewerTool"`
	// CA is its API's certificate authority as listed (nil when not listed),
	// which a sync compares with the entries'. It stays in Go.
	CA []byte `json:"-"`
}

// decodeCA is a certificate authority as a cloud lists it (base64, as an
// entry's certificate-authority-data); nil when there is none or it does not decode.
func decodeCA(encoded string) []byte {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(data) == 0 {
		return nil
	}
	return data
}

// cloudPin is what an entry gets so it keeps acting as its identity wherever
// it runs: environment variables and arguments of its exec plugin.
type cloudPin struct {
	Env []string // NAME=value, set or replaced
	// Args are flags, each a group: {"--flag=value"} or {"--flag", "value"}.
	// A group replaces the plugin's own use of the flag, in either form, or
	// is appended whole.
	Args [][]string
}

// cloudCaller runs one CLI call within the job's process limits.
type cloudCaller func(ctx context.Context, call cloudCall) (cloudResult, error)

// cloudProvider is one cloud, over its CLI. Every method may be called
// concurrently for different identities and scopes.
type cloudProvider interface {
	// info finds the provider's tools.
	info(ctx context.Context, call cloudCaller) CloudProviderInfo
	// identities and scopes get shell, the variables of the user's shell
	// (cloud_shellenv.go): defaults, and what the CLI would use there.
	identities(ctx context.Context, call cloudCaller, shell map[string]string) (CloudIdentities, error)
	// checkSignIn fails with class cloudClassSignIn when identity must sign in.
	checkSignIn(ctx context.Context, call cloudCaller, identity string) error
	scopes(ctx context.Context, call cloudCaller, identity string, shell map[string]string) ([]CloudScope, error)
	clusters(ctx context.Context, call cloudCaller, identity, scope string) ([]CloudCluster, error)
	// credentials has the CLI write cluster's entry into the kubeconfig file
	// path (empty or missing before the call).
	credentials(ctx context.Context, call cloudCaller, cluster CloudCluster, path string) error
	// exists asks whether identity's cluster id, listed in scope before, is
	// still there: false only when the cloud says it is not found. An id of
	// another account or project than the one identity and scope look at,
	// and any other answer, is an error: a sync then deletes nothing.
	exists(ctx context.Context, call cloudCaller, identity, scope, id string) (bool, error)
	// signIn runs the interactive sign-in of identity.
	signIn(ctx context.Context, call cloudCaller, identity string) error
	// defaultIdentity is the identity the CLI acts as when none is named, as
	// an exec plugin run without one would: in the app's own environment,
	// which call runs in (cloud_context_signin.go).
	defaultIdentity(ctx context.Context, call cloudCaller) (string, error)
	// signInKind is how identity signs in (cloudSignInBrowser and the
	// others, cloud_context_signin.go): whether signIn can do it at all.
	signInKind(ctx context.Context, call cloudCaller, identity string) (string, error)
	// principal is what a cluster maps identity as — an AWS role or user
	// ARN, a Google account — and its kind ("role", "user", "account"), as
	// its last checkSignIn found it; "" when not known.
	principal(identity string) (name, kind string)
	// pin is what cluster's entry gets to keep its identity (cloudPin); env
	// is the environment the wizard's runs had (where the CLI's configuration
	// was), which the entry must reproduce.
	pin(cluster CloudCluster, env *envList) cloudPin
	// plugins are the exec plugin commands its entries may run (base names).
	plugins() []string
	// processLimit bounds its concurrent CLI processes.
	processLimit() int
}

// Error classes: the wizard acts on these, never on a CLI's text.
const (
	cloudClassNotInstalled = "not-installed"
	cloudClassSignIn       = "sign-in-required"
	cloudClassAPIDisabled  = "api-disabled"
	cloudClassAccessDenied = "access-denied"
	cloudClassNotFound     = "not-found"
	cloudClassIncomplete   = "incomplete"
	cloudClassTimeout      = "timeout"
	cloudClassCancelled    = "cancelled"
	cloudClassFailed       = "failed"

	// cloudClassNoIdentity: the CLI's configuration lacks the identity (an
	// AWS profile removed) — unlike not-found, which is the cloud's own word
	// on a resource, and so tells nothing of a cluster.
	cloudClassNoIdentity = "no-identity"
)

// cloudError is a provider's classified failure.
type cloudError struct {
	Class   string
	Message string
}

func (e *cloudError) Error() string { return e.Message }

// cloudNotice ends a unit that succeeded with something to say. It travels as
// an error so a unit's func returns it, but the job counts the unit done.
type cloudNotice struct {
	Class   string
	Message string
}

func (n *cloudNotice) Error() string { return n.Message }

// classifyCloudError tells err's class and message.
func classifyCloudError(err error) (string, string) {
	var classified *cloudError
	switch {
	case errors.As(err, &classified):
		return classified.Class, classified.Message
	case errors.Is(err, errCloudNotInstalled):
		return cloudClassNotInstalled, err.Error()
	case errors.Is(err, errCloudTimeout):
		return cloudClassTimeout, err.Error()
	case errors.Is(err, errCloudCancelled), errors.Is(err, context.Canceled):
		return cloudClassCancelled, "cancelled"
	}
	return cloudClassFailed, err.Error()
}

// classifyError is classifyCloudError, with "" for no error.
func classifyError(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	return classifyCloudError(err)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// samePath compares two clean paths as the file system does: without regard
// to case on Windows.
func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// cloudMessageLimit bounds the one line of a CLI's error a message quotes, in characters.
const cloudMessageLimit = 300

// cloudMessageLine is line as a message quotes it: trimmed, cut at
// cloudMessageLimit characters, fallback when empty.
func cloudMessageLine(line, fallback string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return fallback
	}
	if runes := []rune(line); len(runes) > cloudMessageLimit {
		line = string(runes[:cloudMessageLimit]) + "…"
	}
	return line
}

// Process limits: every CLI process of the wizard counts against
// cloudProcessLimit (each holds 60–70 MB), and against its provider's own.
const cloudProcessLimit = 6

// cloudProcesses bounds the CLI processes running at once.
type cloudProcesses struct {
	all *semaphore.Weighted
	own map[string]*semaphore.Weighted // by provider
}

func newCloudProcesses(providers map[string]cloudProvider) *cloudProcesses {
	p := &cloudProcesses{all: semaphore.NewWeighted(cloudProcessLimit), own: map[string]*semaphore.Weighted{}}
	for name, provider := range providers {
		p.own[name] = semaphore.NewWeighted(int64(max(1, provider.processLimit())))
	}
	return p
}

// acquire waits for a slot of provider and of all; release gives both back.
func (p *cloudProcesses) acquire(ctx context.Context, provider string) (func(), error) {
	own := p.own[provider]
	if own == nil {
		return nil, fmt.Errorf("unknown provider %q", provider)
	}
	if err := own.Acquire(ctx, 1); err != nil {
		return nil, errCloudCancelled
	}
	if err := p.all.Acquire(ctx, 1); err != nil {
		own.Release(1)
		return nil, errCloudCancelled
	}
	return func() {
		p.all.Release(1)
		own.Release(1)
	}, nil
}

// caller returns a cloudCaller of provider over runner, within the limits.
func (p *cloudProcesses) caller(runner *cloudRunner, provider string) cloudCaller {
	return func(ctx context.Context, call cloudCall) (cloudResult, error) {
		release, err := p.acquire(ctx, provider)
		if err != nil {
			return cloudResult{}, err
		}
		defer release()
		return runner.run(ctx, call)
	}
}

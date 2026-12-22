/*
Copyright 2018 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Origin: k8s.io/client-go@v0.37.1 plugin/pkg/client/auth/exec/exec.go
// Vendored into Scout for ctx-controlled process kill and a
// no-acquire credential gate. Behavioural patches vs upstream:
// (1) the ctx-killable subprocess launch (P4) and its completion callback
// (P10); (2) the getCreds gate (P7) — ErrAcquireDisallowed instead of running
// the plugin when creds are expired on a no-acquire path or while the
// cluster's cooldown is active; (3) the clear-on-silent-success
// hook (P9); (4) the eager credential carrier GetCredsEager (P11)
// — the only credential path since the roundTripper was de-forked;
// (5) the forced re-mint of rejected credentials (P12).
// See execfork/PATCHES.md for the full ledger and the re-vendor procedure.

package execfork

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/pkg/apis/clientauthentication"
	"k8s.io/client-go/pkg/apis/clientauthentication/install"
	clientauthenticationv1 "k8s.io/client-go/pkg/apis/clientauthentication/v1"
	clientauthenticationv1beta1 "k8s.io/client-go/pkg/apis/clientauthentication/v1beta1"
	"k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/tools/metrics"
	"k8s.io/klog/v2"
	"k8s.io/utils/clock"
	"k8s.io/utils/dump"
)

const execInfoEnv = "KUBERNETES_EXEC_INFO"
const installHintVerboseHelp = `

It looks like you are trying to use a client-go credential plugin that is not installed.

To learn more about this feature, consult the documentation available at:
      https://kubernetes.io/docs/reference/access-authn-authz/authentication/#client-go-credential-plugins`

var scheme = runtime.NewScheme()
var codecs = serializer.NewCodecFactory(scheme)

// ErrAcquireDisallowed is returned by getCreds when the cached credentials are
// expired but the caller is on a no-acquire path (acquireAllowed=false): the
// fork refuses to RUN the plugin (no browser). Scout patch P7.
// EXPORTED: the Scout kubernetes layer maps errors.Is(err, ErrAcquireDisallowed)
// onto its own errSignInExpired sentinel (cluster_health.go) — the fork must not
// import the Scout package, so the cross-package mapping lives there.
// Survives %w wrap.
var ErrAcquireDisallowed = errors.New("exec credential acquisition disallowed (no-acquire path); sign-in required")

func init() {
	install.Install(scheme)
}

var (
	// Scout patch: the upstream process-global authenticator cache
	// (globalCache) is removed — incompatible with Scout's per-ClusterManager
	// multi-tenancy boundary. Callers own a *Cache (see NewCache) and pass it
	// into NewAuthenticator. See execfork/PATCHES.md (P2).
	//
	// The list of API versions we accept.
	apiVersions = map[string]schema.GroupVersion{
		clientauthenticationv1beta1.SchemeGroupVersion.String(): clientauthenticationv1beta1.SchemeGroupVersion,
		clientauthenticationv1.SchemeGroupVersion.String():      clientauthenticationv1.SchemeGroupVersion,
	}
)

// NewCache exposes the fork's authenticator cache for per-CM ownership
// (multi-tenancy). Exported type so execauth.Engine can hold it.
func NewCache() *Cache {
	return &Cache{m: make(map[string]*Authenticator)}
}

func cacheKey(conf *api.ExecConfig, cluster *clientauthentication.Cluster) string {
	key := struct {
		conf    *api.ExecConfig
		cluster *clientauthentication.Cluster
	}{
		conf:    conf,
		cluster: cluster,
	}
	return dump.Pretty(key)
}

// Cache holds the fork's authenticator cache. Exported (was unexported
// `cache`) so execauth.Engine in a different package can own one per
// ClusterManager. Scout patch, see execfork/PATCHES.md (P2).
type Cache struct {
	mu sync.Mutex
	m  map[string]*Authenticator
}

func (c *Cache) get(s string) (*Authenticator, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.m[s]
	return a, ok
}

// put inserts an authenticator into the cache. If an authenticator is already
// associated with the key, the first one is returned instead.
func (c *Cache) put(s string, a *Authenticator) *Authenticator {
	c.mu.Lock()
	defer c.mu.Unlock()
	existing, ok := c.m[s]
	if ok {
		return existing
	}
	c.m[s] = a
	return a
}

// sometimes rate limits how often a function f() is called. Specifically, Do()
// will run the provided function f() up to threshold times every interval
// duration.
type sometimes struct {
	threshold int
	interval  time.Duration

	clock clock.Clock
	mu    sync.Mutex

	count  int       // times we have called f() in this window
	window time.Time // beginning of current window of length interval
}

func (s *sometimes) Do(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock.Now()
	if s.window.IsZero() {
		s.window = now
	}

	// If we are no longer in our saved time window, then we get to reset our run
	// count back to 0 and start increasing towards the threshold again.
	if inWindow := now.Sub(s.window) < s.interval; !inWindow {
		s.window = now
		s.count = 0
	}

	// If we have not run the function more than threshold times in this current
	// time window, we get to run it now!
	if underThreshold := s.count < s.threshold; underThreshold {
		s.count++
		f()
	}
}

// NewAuthenticator builds an Authenticator backed by the CALLER-OWNED cache
// (per-ClusterManager — multi-tenancy). Replaces upstream
// GetAuthenticator's process-global cache. See execfork/PATCHES.md (P2).
func NewAuthenticator(c *Cache, config *api.ExecConfig, cluster *clientauthentication.Cluster) (*Authenticator, error) {
	metrics.EnsureRegistered()
	return newAuthenticator(c, term.IsTerminal, config, cluster)
}

func newAuthenticator(c *Cache, isTerminalFunc func(int) bool, config *api.ExecConfig, cluster *clientauthentication.Cluster) (*Authenticator, error) {
	key := cacheKey(config, cluster)
	if a, ok := c.get(key); ok {
		return a, nil
	}

	gv, ok := apiVersions[config.APIVersion]
	if !ok {
		return nil, fmt.Errorf("exec plugin: invalid apiVersion %q", config.APIVersion)
	}

	// The connrotation tracker + dialer + GetCertHolder/DialHolder setup
	// was REMOVED — they fed only the deleted fork roundTripper / InstallOnRestConfig
	// cert-mode dial. The eager path injects creds into native rest.Config fields and
	// does not bake a fork transport; cert-mode rotation rides informer suspend→revive
	// (accepted), not connrotation.
	if err := ValidatePluginPolicy(config.PluginPolicy); err != nil {
		return nil, fmt.Errorf("invalid plugin policy: %w", err)
	}

	allowlistLookup := sets.New[string]()
	for _, entry := range config.PluginPolicy.Allowlist {
		if entry.Command != "" {
			allowlistLookup.Insert(entry.Command)
		}
	}

	a := &Authenticator{
		// Clean is called to normalize the path to facilitate comparison with
		// the allowlist, when present
		cmd:                filepath.Clean(config.Command),
		args:               config.Args,
		group:              gv,
		cluster:            cluster,
		provideClusterInfo: config.ProvideClusterInfo,

		allowlistLookup:  allowlistLookup,
		execPluginPolicy: config.PluginPolicy,

		installHint: config.InstallHint,
		sometimes: &sometimes{
			threshold: 10,
			interval:  time.Hour,
			clock:     clock.RealClock{},
		},

		stdin:           os.Stdin,
		stderr:          os.Stderr,
		interactiveFunc: func() (bool, error) { return isInteractive(isTerminalFunc, config) },
		now:             time.Now,
		environ:         os.Environ,
	}

	for _, env := range config.Env {
		a.env = append(a.env, env.Name+"="+env.Value)
	}

	return c.put(key, a), nil
}

func isInteractive(isTerminalFunc func(int) bool, config *api.ExecConfig) (bool, error) {
	var shouldBeInteractive bool
	switch config.InteractiveMode {
	case api.NeverExecInteractiveMode:
		shouldBeInteractive = false
	case api.IfAvailableExecInteractiveMode:
		shouldBeInteractive = !config.StdinUnavailable && isTerminalFunc(int(os.Stdin.Fd()))
	case api.AlwaysExecInteractiveMode:
		if !isTerminalFunc(int(os.Stdin.Fd())) {
			return false, errors.New("standard input is not a terminal")
		}
		if config.StdinUnavailable {
			suffix := ""
			if len(config.StdinUnavailableMessage) > 0 {
				// only print extra ": <message>" if the user actually specified a message
				suffix = fmt.Sprintf(": %s", config.StdinUnavailableMessage)
			}
			return false, fmt.Errorf("standard input is unavailable%s", suffix)
		}
		shouldBeInteractive = true
	default:
		return false, fmt.Errorf("unknown interactiveMode: %q", config.InteractiveMode)
	}

	return shouldBeInteractive, nil
}

// Authenticator is a client credential provider that rotates credentials by executing a plugin.
// The plugin input and output are defined by the API group client.authentication.k8s.io.
type Authenticator struct {
	// Set by the config
	cmd                string
	args               []string
	group              schema.GroupVersion
	env                []string
	cluster            *clientauthentication.Cluster
	provideClusterInfo bool

	allowlistLookup  sets.Set[string]
	execPluginPolicy api.PluginPolicy

	// Used to avoid log spew by rate limiting install hint printing. We didn't do
	// this by interval based rate limiting alone since that way may have prevented
	// the install hint from showing up for kubectl users.
	sometimes   *sometimes
	installHint string

	// Stubbable for testing
	stdin           io.Reader
	stderr          io.Writer
	interactiveFunc func() (bool, error)
	now             func() time.Time
	environ         func() []string

	// Cached results.
	//
	// The mutex also guards calling the plugin. Since the plugin could be
	// interactive we want to make sure it's only called once.
	mu          sync.Mutex
	cachedCreds *credentials
	exp         time.Time
	// connTracker / getCert / dial were REMOVED — they fed the deleted fork
	// roundTripper + connrotation cert-mode dial (InstallOnRestConfig). The eager path
	// injects creds into native rest.Config fields; cert rotation rides suspend→revive.

	// ── Scout patch P12: forced re-mint of REJECTED credentials ──
	//
	// exp answers "has the token expired", which is NOT the question that matters:
	// a token can be valid by the clock and refused by the API server (a revoked
	// grant, a rotated signing key). Before P12 nothing could express that, so
	// getCreds served the rejected token from cache until its nominal expiry — up
	// to an hour for gcloud — and EagerCreds.Refresh(true), despite its name,
	// returned the very same token.
	//
	// rejectedToken is the token the API server refused, recorded by MarkRejected
	// from the Scout-side 401 round-tripper. "" = no episode in progress.
	rejectedToken string `datapolicy:"token"`
	// lastRemintAt is when the plugin was last ASKED because of a rejection.
	//
	// ⚠️ IT BELONGS TO THE AUTHENTICATOR, NOT TO THE EPISODE, and MarkRejected must
	// never reset it. Some plugins mint a fresh token on every invocation even when
	// the session behind it is dead — `aws eks get-token` prints a new presigned URL
	// with a new X-Amz-Date each time. For such a plugin a per-episode timer would
	// be defeated completely: re-mint → different token → episode "recovered" → next
	// 401 opens a NEW episode with a zeroed timer → re-mint again, i.e. one plugin
	// launch per request, forever. Surviving episode boundaries is what makes this a
	// rate limit rather than a decoration.
	lastRemintAt time.Time
	// remintInterval is the minimum gap between rejection-driven re-mints. Zero
	// disables the whole P12 apparatus and leaves fork behaviour byte-for-byte
	// upstream. Installed by the engine via SetRemintInterval.
	//
	// This is a RATE LIMIT, not a trust signal — the difference is what separates
	// P12 from the RETIRED P8. P8 gated re-mints on the age of the k8s token, which
	// measured the wrong thing (token lifetime, not federation-session liveness), so
	// a dead-session cluster sailed through it. Here the trust signal is the 401
	// itself; the interval only bounds how often we may ask the plugin again.
	remintInterval time.Duration
	// credGen changes ONLY when the cached token changes. It exists so MarkRejected
	// cannot mark a token that was rotated between the request leaving and its 401
	// coming back: the Scout 401-RT snapshots the generation BEFORE the request and
	// passes it back, and a mismatch means the 401 was about a token we have already
	// replaced. It is a RACE MARKER, not a way to keep the token inside the package
	// (the token already crosses the boundary on every request via EagerCred.Token);
	// the 401-RT simply cannot know which token was sent, because the injector sets
	// the header below it, on its own clone of the request.
	credGen uint64

	// newCmd is the Scout ctx-killable command factory. When non-nil,
	// refreshCredsLocked builds the plugin *exec.Cmd via this factory instead
	// of plain exec.Command, so the engine can install CommandContext + the
	// platform kill plumbing. nil = upstream-parity launch (exec.Command).
	// ⚠️ MUST be set ONLY via SetNewCmd (set-if-nil under a.mu). Direct
	// mutation is a DATA RACE against concurrent refreshCredsLocked waiters
	// that read a.newCmd under a.mu (this Authenticator is published to the
	// cache before the engine installs the factory). See execfork/PATCHES.md.
	newCmd func(name string, args ...string) *exec.Cmd

	// onLaunchDone, when installed by the engine via SetOnLaunchDone,
	// is a completion callback fired on EVERY refreshCredsLocked return (success
	// or error) via a `defer` placed right after the newCmd build. The engine
	// uses it to deregister the launch from its per-cluster live-launch registry
	// PROMPTLY — exec.CommandContext does NOT cancel the per-launch ctx on a
	// clean cmd.Run() return, so an engine-side ctx.Done watcher would only fire
	// at the dur deadline (leaking the entry / inflating the kill count). nil =
	// no engine hook (upstream-parity). ⚠️ MUST be set ONLY via SetOnLaunchDone
	// (set-if-nil under a.mu) — same data-race hazard as newCmd (a is published
	// to the cache before the engine installs the hook). See execfork/PATCHES.md (P10).
	onLaunchDone func()

	// onStarted, when installed by the engine via SetOnStarted, is called with
	// the plugin's pid right after the process starts and before the fork waits
	// for it — the one moment the engine can act on the live process (the engine
	// lowers its scheduling priority). Called under a.mu, like onLaunchDone. nil =
	// upstream parity. ⚠️ MUST be set ONLY via SetOnStarted (set-if-nil under
	// a.mu) — same data-race hazard as newCmd. See execfork/PATCHES.md (P13).
	onStarted func(pid int)
}

// SetNewCmd installs the Scout ctx-killable command factory. Set-if-nil
// under a.mu so it composes safely with concurrent getCreds()/refreshCredsLocked
// waiters sharing this cached Authenticator (a is published to the cache before
// the engine calls this). Idempotent: a second call when newCmd is already set
// is a no-op (the cache-key implies the same dur — see execauth.Engine). The
// mutex is REQUIRED: the read of a.newCmd at the launch site runs under a.mu
// (refreshCredsLocked), so an unlocked write here would be a -race data race.
// Scout export. See execfork/PATCHES.md (P4).
func (a *Authenticator) SetNewCmd(fn func(name string, args ...string) *exec.Cmd) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.newCmd == nil {
		a.newCmd = fn
	}
}

// SetOnLaunchDone installs the engine's per-launch completion callback.
// Set-if-nil under a.mu so it composes safely with concurrent
// getCreds()/refreshCredsLocked waiters sharing this cached Authenticator (a is
// published to the cache before the engine calls this). Idempotent: a second
// call when onLaunchDone is already set is a no-op (first fn wins). The mutex is
// REQUIRED: refreshCredsLocked reads a.onLaunchDone under a.mu, so an unlocked
// write here would be a -race data race. Scout export. See execfork/PATCHES.md (P10).
func (a *Authenticator) SetOnLaunchDone(fn func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.onLaunchDone == nil {
		a.onLaunchDone = fn
	}
}

// SetOnStarted installs the engine's post-start callback, which receives the
// plugin's pid. Set-if-nil under a.mu for the same reason as SetOnLaunchDone:
// refreshCredsLocked reads a.onStarted under a.mu, and this Authenticator is
// published to the cache before the engine installs the hook. The callback runs
// under a.mu, so it must not take a.mu or block. Scout export. See
// execfork/PATCHES.md (P13).
func (a *Authenticator) SetOnStarted(fn func(pid int)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.onStarted == nil {
		a.onStarted = fn
	}
}

type credentials struct {
	token string           `datapolicy:"token"`
	cert  *tls.Certificate `datapolicy:"secret-key"`
}

// NOTE: UpdateTransportConfig (the token-wrap half that wired the fork
// roundTripper + connrotation cert dial onto a transport.Config) was DELETED with the
// lazy fork-RT path. Credentials now flow eagerly via GetCredsEager → native
// rest.Config fields (no baked roundTripper).

// EagerCred is the EXPORTED credential carrier the Scout eager-resolve path
// consumes across the package boundary. The fork resolves creds
// into the UNEXPORTED *credentials struct (token / cert), which cannot cross to
// the execauth engine or the kubernetes resolver as a named type — so
// GetCredsEager projects it into this carrier, preserving BOTH the token and the
// cert (cert-mode must not be flattened away). Scout patch P11.
//
// For cert mode the carrier exposes the PEM-encoded CertData/KeyData (the form
// rest.Config.TLSClientConfig consumes natively) AND the parsed *tls.Certificate
// (the attach guard checks the live cert). The PEM is re-encoded from the
// parsed *tls.Certificate (the fork keeps only the parsed form on *credentials,
// not the original PEM strings) — see GetCredsEager.
type EagerCred struct {
	// Token is the bearer token a token-mode plugin returned (empty for cert mode).
	Token string
	// Cert is the parsed client certificate a cert-mode plugin returned (nil for token mode).
	Cert *tls.Certificate
	// CertData / KeyData are the PEM-encoded cert + key for cert mode (nil for
	// token mode), injected straight into rest.Config.TLSClientConfig.
	CertData []byte
	KeyData  []byte
}

// GetCredsEager runs the plugin NOW under the Scout-driven launch moment
// and returns the resolved credential WITHOUT baking transport.
// It delegates to the EXISTING getCreds — which holds a.mu across
// the cached-fresh check + refreshCredsLocked = the FREE per-Authenticator
// single-flight, so N concurrent eager callers on the SAME Authenticator coalesce
// to ONE plugin launch. acquireAllowed / cooldownActive / clearOnSuccess ride this
// single eager acquire exactly as they ride the per-client roundTripper today
// (P7 / P7-ext / P9) — the gate semantics are reused verbatim.
//
// Crucially it does NOT call InstallOnRestConfig: TLS stays intact, ExecProvider is
// NOT nilled here (the Scout resolver disarms it on the rest.Config), WrapTransport
// is NOT cleared. The old TLS break (cleared TLS on the upgrade transport) is gone
// because we never bake. getCreds takes NO ctx (the engine owns the per-launch
// bounded ctx via SetNewCmd) and returns the unexported *credentials — projected
// into the exported EagerCred carrier so it crosses to execauth/kubernetes.
// Scout patch P11. See execfork/PATCHES.md.
func (a *Authenticator) GetCredsEager(acquireAllowed bool, cooldownActive func() bool, clearOnSuccess func()) (*EagerCred, error) {
	creds, err := a.getCreds(acquireAllowed, cooldownActive, clearOnSuccess)
	if err != nil {
		// ErrAcquireDisallowed / plugin-run failure surfaces to the resolver,
		// which maps it via MapAuthFailure.
		return nil, err
	}
	out := &EagerCred{Token: creds.token, Cert: creds.cert}
	if creds.cert != nil {
		certPEM, keyPEM, perr := encodeCertPEM(creds.cert)
		if perr != nil {
			return nil, fmt.Errorf("execfork: re-encoding eager client cert: %w", perr)
		}
		out.CertData = certPEM
		out.KeyData = keyPEM
	}
	return out, nil
}

// encodeCertPEM re-encodes a parsed *tls.Certificate back to PEM CertData/KeyData
// for rest.Config.TLSClientConfig (the fork stores only the parsed form on
// *credentials, not the plugin's original PEM strings). Scout patch P11.
func encodeCertPEM(cert *tls.Certificate) (certPEM, keyPEM []byte, err error) {
	var certBuf bytes.Buffer
	for _, der := range cert.Certificate {
		if e := pem.Encode(&certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: der}); e != nil {
			return nil, nil, e
		}
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		return nil, nil, err
	}
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certBuf.Bytes(), keyPEM, nil
}

// NOTE: InstallOnRestConfig (P6), the roundTripper struct (with the
// RT-side P7 acquireAllowed / P7-ext cooldownActive / P9 clearOnSuccess fields),
// WrappedRoundTripper and RoundTrip were ALL DELETED — the lazy fork-baked transport
// is gone. Credentials are resolved eagerly via GetCredsEager and injected into native
// rest.Config fields by the Scout resolver (exec_resolve.go). The reactive 401 refresh
// is now the Scout-side class-aware 401-RT, not the fork's native maybeRefreshCreds.
// The SHARED getCreds gate (acquireAllowed / cooldownActive / clearOnSuccess) survives
// below — GetCredsEager drives it.

func (a *Authenticator) credsExpired() bool {
	if a.exp.IsZero() {
		return false
	}
	return a.now().After(a.exp)
}

// remintDueLocked reports whether the cached credentials are under an active
// rejection episode AND the rate limit allows asking the plugin again. CALLER
// MUST HOLD a.mu. Scout patch P12.
//
// A zero lastRemintAt (nothing asked yet on this Authenticator) makes the first
// attempt of an episode immediate; every later one waits out remintInterval.
func (a *Authenticator) remintDueLocked() bool {
	if a.rejectedToken == "" || a.remintInterval <= 0 {
		return false
	}
	return a.now().Sub(a.lastRemintAt) >= a.remintInterval
}

// MarkRejected records that the API server refused the currently cached token, so
// the next eligible getCreds re-runs the plugin instead of serving it. Returns
// true only when this call STARTED an episode — the Scout layer logs that edge.
// Scout patch P12. See execfork/PATCHES.md.
//
// gen is the credential generation the caller observed BEFORE it sent the request
// that came back 401. A mismatch means the token was rotated in the meantime, so
// the 401 was about credentials we have already replaced and marking would be
// wrong — a false rejection would cost a needless launch and a red window.
//
// ⚠️ Deliberately does NOT touch lastRemintAt: see the field comment. Resetting
// the timer per episode is what would let a plugin that mints a fresh token every
// call bypass the rate limit entirely.
func (a *Authenticator) MarkRejected(gen uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.remintInterval <= 0 {
		return false // P12 disabled: leave no state behind
	}
	if a.cachedCreds == nil || a.credGen != gen {
		return false
	}
	if a.rejectedToken == a.cachedCreds.token {
		return false // episode already open — not an edge
	}
	a.rejectedToken = a.cachedCreds.token
	return true
}

// CredGeneration returns the counter that changes whenever the cached token
// changes. Cheap, launch-free read for the 401 round-tripper's pre-request
// snapshot. Scout patch P12.
func (a *Authenticator) CredGeneration() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.credGen
}

// SetRemintInterval installs the rejection re-mint rate limit. Set-if-zero under
// a.mu, exactly like SetNewCmd / SetOnLaunchDone: this Authenticator is published
// to the shared cache before the engine configures it, so an unlocked write would
// be a -race data race against concurrent getCreds readers. Zero (never set)
// leaves the P12 apparatus off and fork behaviour byte-for-byte upstream.
// Scout patch P12.
func (a *Authenticator) SetRemintInterval(d time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.remintInterval == 0 {
		a.remintInterval = d
	}
}

// NOTE: cert() (the orphaned GetCert callback) was DELETED with the fork
// roundTripper / connrotation cert-mode dial. Cert-mode creds are now resolved eagerly
// via GetCredsEager → encodeCertPEM → native rest.Config TLSClientConfig.CertData/KeyData;
// mid-session rotation rides informer suspend→revive (accepted), not connrotation.

// getCreds returns valid credentials, refreshing via the plugin if the cache is
// expired. acquireAllowed gates that refresh: when false and the cache is
// expired, getCreds returns ErrAcquireDisallowed WITHOUT running the plugin
// (no browser) — the P7 no-acquire gate. Holds a.mu across the
// cached-check and the refresh, so an acquire-allowed refresh that wins the lock
// populates the shared cache for a concurrent no-acquire caller (auto-green).
//
// P12 adds ONE more way out of the cache: credentials the API server has
// rejected. See the field block above for why expiry alone was the wrong question.
// The rejection is re-tried on a timer rather than once, because the plugin may
// serve its OWN stale cache — measured: `gcloud auth login` does not invalidate
// gke-gcloud-auth-plugin's token file, so the plugin keeps returning the dead
// token until that file expires. A one-shot re-mint would give up exactly there;
// the timer means the cluster heals by itself within one interval of the external
// state being fixed, with no click and no restart.
func (a *Authenticator) getCreds(acquireAllowed bool, cooldownActive func() bool, clearOnSuccess func()) (*credentials, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// P12: staleOK is remembered BEFORE any fall-through, because a
	// rejection must never DOWNGRADE a cache hit into an error. Without it a
	// caller with acquireAllowed=false would start receiving ErrAcquireDisallowed
	// where it receives credentials today, and that error takes a different route
	// through MapAuthFailure — different cluster status, different reason. The
	// change stays additive: behaviour differs only for callers that were already
	// entitled to run the plugin.
	staleOK := a.cachedCreds != nil && !a.credsExpired()
	remintNow := a.remintDueLocked()
	if staleOK && !remintNow {
		return a.cachedCreds, nil
	}

	// No-acquire gate (P7) + dynamic cooldown overlay (P7 ext): expired
	// creds + a caller that is NOT allowed to acquire (static acquireAllowed=false)
	// OR a cluster currently in the post-timeout-kill cooldown → refuse to run the
	// plugin (zero browser). The cooldown is re-queried HERE, under a.mu, AFTER the
	// cache-fresh check — so a reused client (acquireAllowed=true, built while the
	// session was alive) whose cluster entered cooldown is refused on its NEXT
	// acquire, and every caller queued on a.mu behind a timeout-killed launch sees
	// the freshly-armed cooldown → the build-once-reuse storm caps at 1.
	// nil cooldownActive (probe path / cert) = no cooldown gating (re-auth must work).
	if !acquireAllowed || (cooldownActive != nil && cooldownActive()) {
		// P12: the rejection path never turns a cache hit into an error.
		// NOTE that no attempt was made here, so lastRemintAt is deliberately NOT
		// advanced — the very next call retries as soon as the gate opens.
		//
		// ⚠️ THIS IS ALSO WHERE THE RE-MINT CYCLE STOPS, and that is not an
		// oversight. The cooldown is armed at the START of every launch
		// (execauth markLaunchCooldown) and cleared only after a SUCCESSFUL
		// one, so a plugin that exits non-zero — a fully revoked grant — leaves it
		// armed, and this gate then refuses every further re-mint. That lockout is
		// handled elsewhere (the cooldown duration for Silent-class clusters);
		// P12 deliberately does not reach past this gate, because carving Silent
		// out of it here would be that fix made in the wrong place and almost
		// certainly with the wrong predicate.
		if staleOK {
			return a.cachedCreds, nil
		}
		return nil, ErrAcquireDisallowed
	}

	// P12: stamp the ATTEMPT, not the success — a plugin that fails or hangs
	// must still consume its slot in the interval, or a dead session turns the
	// retry loop into a storm. Same reasoning as markLaunchCooldown arming
	// on-launch rather than post-kill.
	prevToken := ""
	if a.cachedCreds != nil {
		prevToken = a.cachedCreds.token
	}
	if a.rejectedToken != "" {
		a.lastRemintAt = a.now()
	}

	if err := a.refreshCredsLocked(); err != nil {
		if staleOK {
			return a.cachedCreds, nil // P12: no downgrade to an error, see above
		}
		return nil, err
	}

	// P12: the comparison decides ONE thing — whether the episode is over.
	// It does NOT stop the retries. A plugin serving its own stale cache returns the
	// same token indefinitely; giving up there would rebuild the sticky lockout in a
	// new place. The result is used here and not stored: a "was the last
	// re-mint barren" field would have no honest reader (the caller cannot tell an
	// attempt from a skipped interval), and the observability of that state belongs
	// to the reason model.
	if a.cachedCreds != nil {
		if a.cachedCreds.token != prevToken {
			a.credGen++
		}
		if a.rejectedToken != "" && a.cachedCreds.token != a.rejectedToken {
			a.rejectedToken = "" // the plugin produced a DIFFERENT token — episode over
		}
	}

	// P9: the launch armed the on-launch cooldown (engine markLaunchCooldown).
	// A silent refresh just succeeded (creds minted, no 300s browser block), so clear
	// the cooldown — otherwise a healthy sub-second refresh leaves the cluster gated
	// (looks dead though the session is live). Fired under a.mu, AFTER the
	// successful refresh and ONLY on this path (NOT the cached-fresh early return,
	// which runs no launch — clearing there would race the engine's arm/clear
	// lifecycle). The closure is a Scout-layer func() { engine.ClearCooldown }
	// (the fork never imports execauth). nil on the probe path = no clear.
	if clearOnSuccess != nil {
		clearOnSuccess()
	}

	return a.cachedCreds, nil
}

// NOTE: maybeRefreshCreds (the fork's native next-request 401-refresh,
// driven by the deleted roundTripper.RoundTrip) was DELETED. Reactive token refresh
// on a 401 is now the Scout-side class-aware 401-RT (exec_resolve.go: scoutAuth401RT),
// on the eager path, on the caller's own context. getCreds (the shared gate) is
// the only launch entry.

// refreshCredsLocked executes the plugin and reads the credentials from
// stdout. It must be called while holding the Authenticator's mutex.
func (a *Authenticator) refreshCredsLocked() error {
	interactive, err := a.interactiveFunc()
	if err != nil {
		return fmt.Errorf("exec plugin cannot support interactive mode: %w", err)
	}

	cred := &clientauthentication.ExecCredential{
		Spec: clientauthentication.ExecCredentialSpec{
			Interactive: interactive,
		},
	}
	if a.provideClusterInfo {
		cred.Spec.Cluster = a.cluster
	}

	env := append(a.environ(), a.env...)
	data, err := runtime.Encode(codecs.LegacyCodec(a.group), cred)
	if err != nil {
		return fmt.Errorf("encode ExecCredentials: %v", err)
	}
	env = append(env, fmt.Sprintf("%s=%s", execInfoEnv, data))

	stdout := &bytes.Buffer{}
	// Scout patch: ctx-killable launch. a.newCmd (when installed by the
	// engine via SetNewCmd) derives a FRESH bounded ctx from the engine ctx,
	// then installs CommandContext + the platform kill plumbing (Setpgid +
	// Cancel SIGKILL -pgid + WaitDelay on Unix; Cancel + WaitDelay only on
	// Windows). ctx = engine bounded ctx (NOT per-request).
	// env/stdio still set below (unchanged from upstream). nil-safe fallback =
	// upstream parity for any path without an engine. Read here under a.mu
	// (refreshCredsLocked holds it); SetNewCmd writes under the same a.mu — so
	// the read/write are mutex-guarded: race-free. See execfork/PATCHES.md (P4).
	var cmd *exec.Cmd
	if a.newCmd != nil {
		cmd = a.newCmd(a.cmd, a.args...)
	} else {
		cmd = exec.Command(a.cmd, a.args...)
	}
	// Scout patch: fire the engine's per-launch completion callback on
	// EVERY return path (success past cmd.Wait(), and ALL error returns) while a.mu
	// is still held. refreshCredsLocked holds a.mu through every return,
	// so the deferred callback runs under a.mu — the engine deregisters the launch
	// from its live-launch registry PROMPTLY (not at the dur deadline). nil-safe.
	// See execfork/PATCHES.md (P10).
	if a.onLaunchDone != nil {
		defer a.onLaunchDone()
	}
	cmd.Env = env
	cmd.Stderr = a.stderr
	cmd.Stdout = stdout
	if interactive {
		cmd.Stdin = a.stdin
	}

	err = a.updateCommandAndCheckAllowlistLocked(cmd)
	incrementPolicyMetric(err)
	if err != nil {
		return err
	}

	// Scout patch: cmd.Run() split into Start + Wait so the engine's onStarted
	// hook sees the live pid. Same errors and metric as Run: Run is exactly
	// Start, then Wait when Start succeeded. See execfork/PATCHES.md (P13).
	err = cmd.Start()
	if err == nil {
		if a.onStarted != nil {
			a.onStarted(cmd.Process.Pid)
		}
		err = cmd.Wait()
	}
	incrementCallsMetric(err)
	if err != nil {
		return a.wrapCmdRunErrorLocked(err)
	}

	_, gvk, err := codecs.UniversalDecoder(a.group).Decode(stdout.Bytes(), nil, cred)
	if err != nil {
		return fmt.Errorf("decoding stdout: %v", err)
	}
	if gvk.Group != a.group.Group || gvk.Version != a.group.Version {
		return fmt.Errorf("exec plugin is configured to use API version %s, plugin returned version %s",
			a.group, schema.GroupVersion{Group: gvk.Group, Version: gvk.Version})
	}

	if cred.Status == nil {
		return fmt.Errorf("exec plugin didn't return a status field")
	}
	if cred.Status.Token == "" && cred.Status.ClientCertificateData == "" && cred.Status.ClientKeyData == "" {
		return fmt.Errorf("exec plugin didn't return a token or cert/key pair")
	}
	if (cred.Status.ClientCertificateData == "") != (cred.Status.ClientKeyData == "") {
		return fmt.Errorf("exec plugin returned only certificate or key, not both")
	}

	if cred.Status.ExpirationTimestamp != nil {
		a.exp = cred.Status.ExpirationTimestamp.Time
	} else {
		a.exp = time.Time{}
	}

	newCreds := &credentials{
		token: cred.Status.Token,
	}
	if cred.Status.ClientKeyData != "" && cred.Status.ClientCertificateData != "" {
		cert, err := tls.X509KeyPair([]byte(cred.Status.ClientCertificateData), []byte(cred.Status.ClientKeyData))
		if err != nil {
			return fmt.Errorf("failed parsing client key/certificate: %v", err)
		}

		// Leaf is initialized to be nil:
		//  https://golang.org/pkg/crypto/tls/#X509KeyPair
		// Leaf certificate is the first certificate:
		//  https://golang.org/pkg/crypto/tls/#Certificate
		// Populating leaf is useful for quickly accessing the underlying x509
		// certificate values.
		cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return fmt.Errorf("failed parsing client leaf certificate: %v", err)
		}
		newCreds.cert = &cert
	}

	oldCreds := a.cachedCreds
	a.cachedCreds = newCreds
	// The connTracker.CloseAll() on cert rotation was REMOVED — the fork no
	// longer owns any connections (the baked roundTripper / connrotation dialer is
	// deleted). Cert-mode rotation now rides informer suspend→revive (accepted).
	// The rotation-age metric observation is retained (cheap, useful telemetry).
	if oldCreds != nil && !reflect.DeepEqual(oldCreds.cert, a.cachedCreds.cert) {
		// Can be nil if the exec auth plugin only returned token auth.
		if oldCreds.cert != nil && oldCreds.cert.Leaf != nil {
			metrics.ClientCertRotationAge.Observe(time.Since(oldCreds.cert.Leaf.NotBefore))
		}
	}

	// Scout patch: cert-expiry Prometheus gauge not exported; the
	// upstream expirationMetrics tracker (a never-evicted per-Authenticator
	// map) is removed to avoid unbounded growth. See execfork/PATCHES.md (P3).
	return nil
}

// wrapCmdRunErrorLocked pulls out the code to construct a helpful error message
// for when the exec plugin's binary fails to Run().
//
// It must be called while holding the Authenticator's mutex.
func (a *Authenticator) wrapCmdRunErrorLocked(err error) error {
	switch err.(type) {
	case *exec.Error: // Binary does not exist (see exec.Error).
		builder := strings.Builder{}
		fmt.Fprintf(&builder, "exec: executable %s not found", a.cmd)

		a.sometimes.Do(func() {
			fmt.Fprint(&builder, installHintVerboseHelp)
			if a.installHint != "" {
				fmt.Fprintf(&builder, "\n\n%s", a.installHint)
			}
		})

		return errors.New(builder.String())

	case *exec.ExitError: // Binary execution failed (see exec.Cmd.Run()).
		e := err.(*exec.ExitError)
		return fmt.Errorf(
			"exec: executable %s failed with exit code %d",
			a.cmd,
			e.ProcessState.ExitCode(),
		)

	default:
		return fmt.Errorf("exec: %v", err)
	}
}

// `updateCommandAndCheckAllowlistLocked` determines whether or not the specified executable may run
// according to the credential plugin policy. If the plugin is allowed, `nil`
// is returned. If the plugin is not allowed, an error must be returned
// explaining why.
func (a *Authenticator) updateCommandAndCheckAllowlistLocked(cmd *exec.Cmd) error {
	switch a.execPluginPolicy.PolicyType {
	case "", api.PluginPolicyAllowAll:
		return nil
	case api.PluginPolicyDenyAll:
		return fmt.Errorf("plugin %q not allowed: policy set to %q", a.cmd, api.PluginPolicyDenyAll)
	case api.PluginPolicyAllowlist:
		return a.checkAllowlistLocked(cmd)
	default:
		return fmt.Errorf("unknown plugin policy %q", a.execPluginPolicy.PolicyType)
	}
}

// `checkAllowlistLocked` checks the specified plugin against the allowlist,
// and may update the Authenticator's allowlistLookup set.
func (a *Authenticator) checkAllowlistLocked(cmd *exec.Cmd) error {
	// a.cmd is the original command as specified in the configuration, then filepath.Clean().
	// cmd.Path is the possibly-resolved command.
	// If either are an exact match in the allowlist, return success.
	if a.allowlistLookup.Has(a.cmd) || a.allowlistLookup.Has(cmd.Path) {
		return nil
	}

	var cmdResolvedPath string
	var cmdResolvedErr error
	if cmd.Path != a.cmd {
		// cmd.Path changed, use the already-resolved LookPath results
		cmdResolvedPath = cmd.Path
		cmdResolvedErr = cmd.Err
	} else {
		// cmd.Path is unchanged, do LookPath ourselves
		cmdResolvedPath, cmdResolvedErr = exec.LookPath(cmd.Path)
		// update cmd.Path to cmdResolvedPath so we only run the resolved path
		if cmdResolvedPath != "" {
			cmd.Path = cmdResolvedPath
		}
	}

	if cmdResolvedErr != nil {
		return fmt.Errorf("plugin path %q cannot be resolved for credential plugin allowlist check: %w", cmd.Path, cmdResolvedErr)
	}

	// cmdResolvedPath may have changed, and the changed value may be in the allowlist
	if a.allowlistLookup.Has(cmdResolvedPath) {
		return nil
	}

	// There is no verbatim match
	a.resolveAllowListEntriesLocked(cmd.Path)

	// allowlistLookup may have changed, recheck
	if a.allowlistLookup.Has(cmdResolvedPath) {
		return nil
	}

	return fmt.Errorf("plugin path %q is not permitted by the credential plugin allowlist", cmd.Path)
}

// resolveAllowListEntriesLocked tries to resolve allowlist entries with LookPath,
// and adds successfully resolved entries to allowlistLookup.
// The optional commandHint can be used to limit which entries are resolved to ones which match the hint basename.
func (a *Authenticator) resolveAllowListEntriesLocked(commandHint string) {
	hintName := filepath.Base(commandHint)
	for _, entry := range a.execPluginPolicy.Allowlist {
		entryBasename := filepath.Base(entry.Command)
		if hintName != "" && hintName != entryBasename {
			// we got a hint, and this allowlist entry does not match it
			continue
		}
		entryResolvedPath, err := exec.LookPath(entry.Command)
		if err != nil {
			klog.V(5).ErrorS(err, "resolving credential plugin allowlist", "name", entry.Command)
			continue
		}
		if entryResolvedPath != "" {
			a.allowlistLookup.Insert(entryResolvedPath)
		}
	}
}

func ValidatePluginPolicy(policy api.PluginPolicy) error {
	switch policy.PolicyType {
	// "" is equivalent to "AllowAll"
	case "", api.PluginPolicyAllowAll, api.PluginPolicyDenyAll:
		if policy.Allowlist != nil {
			return fmt.Errorf("misconfigured credential plugin allowlist: plugin policy is %q but allowlist is non-nil", policy.PolicyType)
		}
		return nil
	case api.PluginPolicyAllowlist:
		return validateAllowlist(policy.Allowlist)
	default:
		return fmt.Errorf("unknown plugin policy: %q", policy.PolicyType)
	}
}

var emptyAllowlistEntry api.AllowlistEntry

func validateAllowlist(list []api.AllowlistEntry) error {
	// This will be the case if the user has misspelled the field name for the
	// allowlist. Because this is a security knob, fail immediately rather than
	// proceed when the user has made a mistake.
	if list == nil {
		return fmt.Errorf("credential plugin policy set to %q, but allowlist is unspecified", api.PluginPolicyAllowlist)
	}

	if len(list) == 0 {
		return fmt.Errorf("credential plugin policy set to %q, but allowlist is empty; use %q policy instead", api.PluginPolicyAllowlist, api.PluginPolicyDenyAll)
	}

	for i, item := range list {
		if item == emptyAllowlistEntry {
			return fmt.Errorf("misconfigured credential plugin allowlist: empty allowlist entry #%d", i+1)
		}

		if cleaned := filepath.Clean(item.Command); cleaned != item.Command {
			return fmt.Errorf("non-normalized file path: %q vs %q", item.Command, cleaned)
		} else if item.Command == "" {
			return fmt.Errorf("empty file path: %q", item.Command)
		}
	}

	return nil
}

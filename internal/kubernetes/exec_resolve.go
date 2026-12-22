// exec_resolve.go implements the EAGER exec-auth resolve path.
//
// ClusterManager.GetExecRestConfig sources a RAW (pre-bake) *rest.Config (server
// TLS survives), disarms the built-in exec authenticator FIRST, resolves the
// credential NOW via the killable engine (execauth.Engine.GetCredsEager), and
// injects it into NATIVE rest.Config fields:
//
//   - token mode → restConfig.WrapTransport = a dynamic token-injector that reads
//     Scout's live cred cache on EACH request (M7: pooled clients stay valid across
//     rotation), CHAINED with a thin Scout-side class-aware 401-refresh RT.
//   - cert mode → restConfig.TLSClientConfig.CertData/KeyData set statically from
//     the resolved credential; on expiry the EXISTING informer suspend→revive
//     rebuilds (M5) — no force-SPDY.
//
// TLS stays intact and ExecProvider is nil, so spdy/websocket.RoundTripperFor pick
// up the injector via HTTPWrappersForConfig WITHOUT rebuilding from cleared TLS
// (the original root cause). A per-cluster singleflight.Group (keyed by contextName)
// coalesces N concurrent acquires to ONE plugin launch. The
// fork-baked roundTripper is NEVER installed on this path. After disarm+inject,
// GetExecRestConfig calls applyCallerCredential (copy, then the extension acts as
// the caller, caller_credential.go) — together they form the
// disarm→inject→copy→act order.
//
// Reactive-on-401 ONLY — there is NO token-age timer. The Silent
// 401 retry inherits the CALLER's context and carries no deadline of its own:
// this RT also wraps SPDY exec/port-forward and long-lived watches, so a derived
// deadline over a retried response body would kill the very session it was meant to
// rescue.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"k8s.io/client-go/rest"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/transport"

	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ExecIntent selects the per-call-site gate behavior for the eager resolve
// It is threaded from the consumer call sites, NOT from the
// background-tagged seam.
type ExecIntent int

const (
	// ExecIntentUser — interactive=true, acquireAllowed=true, no cooldown gate,
	// browser ok. For CreateExecSession / AttachPortForward / FileCopy (user-start):
	// a user who explicitly starts a session on a LikelyInteractive/Unknown cluster
	// must get the browser they asked for, not ErrAcquireDisallowed.
	ExecIntentUser ExecIntent = iota
	// ExecIntentBackground — acquireAllowed = backgroundAcquireAllowed (class-aware,
	// behavioral), class-aware silent-401 only, cooldown overlay. For PF 5-min probe /
	// spdy auto-reconnect / pollers — a background path must NOT pop a browser.
	ExecIntentBackground
	// ExecIntentProbe — the explicit ProbeCluster re-auth click.
	// acquireAllowed=true (a user click MAY launch sign-in), respectCooldown=false
	// (the explicit re-auth must NEVER be cooldown-gated, else the cooldown — cleared
	// only on probe success — would never clear → permanent lockout), and
	// interactive forced-Never for Silent classes via probeExecInteractive (a Silent
	// gcloud/aws plugin must not pop a background browser on a probe). Matches neither
	// User (over-allows a browser on Silent) nor Background (wrongly cooldown-gates the
	// click). SINGLE call site: runProbeAttempt.
	ExecIntentProbe
	// ExecIntentSilentReval — the silent revalidation on the NeedsAuth
	// reachability down→up edge. It must auto-green when the user's RECENT
	// interactive-click sign-in (whose token the fork cached under the IfAvailable
	// InteractiveMode key, exec_resolve.go ExecIntentProbe) is now reachable again —
	// WITHOUT popping a browser. So it borrows ExecIntentProbe's CACHE KEY
	// (interactive=probeExecInteractive ⇒ same effConfigForLaunch InteractiveMode ⇒
	// HITS the click's cached Authenticator) but uses Background's NO-LAUNCH
	// discipline (acquireAllowed=FALSE ⇒ a cache miss/expiry returns
	// ErrAcquireDisallowed instead of running the plugin ⇒ never a browser, storm-safe
	// by construction; stays-NEEDS_AUTH holds). respectCooldown=false so the
	// cooldown the click itself armed (markLaunchCooldown) does not block the
	// cached-token read (same reasoning as ExecIntentProbe). Neither User
	// (would launch a browser) nor Background (interactive=false misses the click's
	// cache key + cooldown-gates acquireAllowed) fits — hence a 4th intent.
	// SINGLE call site: silentValidate (cluster_reachability.go), used by
	// silentRevalidateNeedsAuth and the data-path mark re-check.
	ExecIntentSilentReval
	// ExecIntentForcedPass — the forced validation pass: an explicit user
	// ForceRevalidate, and the INITIAL pass, over clusters the background gate would
	// otherwise skip. interactive=FALSE (never a browser), acquireAllowed class-aware
	// (LikelyInteractive still stays out), respectCooldown=TRUE and gateCooldown=FALSE.
	//
	// That last pair is the whole point, and it is NOT interchangeable with
	// respectCooldown=false. respectCooldown drives the priority bypass in
	// GetCredsEager: express the forced pass as respectCooldown=false and every one of
	// up to 58 clusters bypasses the concurrent-launch cap at once, which is precisely
	// the storm the cap was added for. gateCooldown=false opens the gate for this
	// launch WITHOUT touching the bypass, and respectCooldown=true keeps
	// clearOnSuccess wired so a successful forced launch still ENDS the episode.
	//
	// ⚠️ It is deliberately NOT ExecIntentProbe: Probe resolves interactive through
	// probeExecInteractive, which is true for every non-Silent class — a batch of
	// browsers over the whole kubeconfig.
	//
	// Call sites: the dispatch worker in validateAllClusters (FORCED + INITIAL) and
	// TriggerSingleValidation, both via validateClusterHealthForcedPass, and both only
	// for Silent clusters: the bucket sort sends the other classes to reachability.
	ExecIntentForcedPass
)

// execGate is the per-call-site gate the resolver hands to the engine. A struct
// rather than five positional results: gateForIntent's answer is consumed far from
// its definition, and `return false, true, true, false, ttl` at five call sites is
// both unreadable and trivially mis-ordered. Same reasoning that made EngineOption
// variadic rather than positional.
type execGate struct {
	// interactive selects InteractiveMode, and therefore the fork cache key.
	interactive bool
	// acquireAllowed gates whether the plugin may RUN at all on a cache miss.
	acquireAllowed bool
	// respectCooldown means the caller participates in the cooldown apparatus:
	// clearOnSuccess is wired, and — by its NEGATION — the priority bypass is
	// armed. Keep it TRUE unless a human is waiting on the result.
	respectCooldown bool
	// gateCooldown means an armed cooldown may REFUSE this launch. Split from
	// respectCooldown so the forced pass can break out of the gate without
	// also disarming the concurrency cap.
	gateCooldown bool
	// cooldownTTL is how long a cooldown armed by THIS launch stays shut. 0 = the
	// FOREVER gate. It is the ONE class-scoped value in the system.
	cooldownTTL time.Duration
}

// gateForIntent maps an ExecIntent to the per-launch gate. USER is
// never cooldown-gated and always allowed to acquire (browser ok); BACKGROUND uses the
// behavioral backgroundAcquireAllowed plus the cooldown overlay; FORCED_PASS
// keeps respectCooldown but drops the gate (see the enum doc).
//
// The cooldown TTL is class-scoped and resolved ONCE here, from the ExecConfig already
// in hand — no rawRestConfigForContext disk read, which is why this site was chosen
// over a predicate deeper in the stack.
func (cm *ClusterManager) gateForIntent(contextName string, exec *clientcmdapi.ExecConfig, intent ExecIntent) execGate {
	ttl := cm.cooldownTTLForClass(exec)
	switch intent {
	case ExecIntentUser:
		return execGate{interactive: true, acquireAllowed: true, cooldownTTL: ttl}
	case ExecIntentBackground:
		return execGate{
			acquireAllowed:  cm.backgroundAcquireAllowed(exec, contextName),
			respectCooldown: true,
			gateCooldown:    true,
			cooldownTTL:     ttl,
		}
	case ExecIntentProbe:
		// Acquire-allowed, NO cooldown gate, interactive only for non-Silent.
		// probeExecInteractive(exec) returns (forceNever, interactive) — we want the
		// SECOND value as the gate's `interactive` flag. It is interactive for any
		// class that may need an acquire (LikelyInteractive OR Unknown, via
		// execRequiresInteractiveAcquire) and forceNever (interactive=false) for
		// Silent classes (no background browser) and the no-exec case.
		_, interactive := cm.probeExecInteractive(exec)
		return execGate{interactive: interactive, acquireAllowed: true, cooldownTTL: ttl}
	case ExecIntentSilentReval:
		// Borrow Probe's cache key (same `interactive` ⇒ same InteractiveMode ⇒
		// HITS the click's cached token), but acquireAllowed=FALSE (cache miss/expiry →
		// ErrAcquireDisallowed, never a plugin run/browser) and no cooldown gate (the
		// click-armed cooldown must not block the cached read). See the enum doc.
		_, interactive := cm.probeExecInteractive(exec)
		return execGate{interactive: interactive, cooldownTTL: ttl}
	case ExecIntentForcedPass:
		// Class-aware exactly like Background — LikelyInteractive stays out,
		// so a 58-cluster forced pass cannot open 58 browsers — but WITHOUT Background's
		// cooldown term. Reusing backgroundAcquireAllowed here would make the intent a
		// no-op: it reads InCooldown and would refuse precisely the clusters this pass
		// exists to reach.
		//
		// The class predicate is spelled out rather than shared with
		// backgroundAcquireAllowed on purpose: extracting a common helper would mean
		// editing cluster_auth_detect.go, a declared do-not-touch line. The two
		// must stay SEMANTICALLY identical. The SOURCE lines differ: backgroundAcquireAllowed
		// nil-guards exec in its own preamble and ends with
		// a bare `return ClassifyExecPlugin(exec) != LikelyInteractive`, while this arm
		// inlines `exec != nil &&`.
		return execGate{
			acquireAllowed:  exec != nil && ClassifyExecPlugin(exec) != LikelyInteractive,
			respectCooldown: true,
			cooldownTTL:     ttl,
		}
	}
	return execGate{
		acquireAllowed:  cm.backgroundAcquireAllowed(exec, contextName),
		respectCooldown: true,
		gateCooldown:    true,
		cooldownTTL:     ttl,
	}
}

// cooldownTTLForClass is THE ONE site where a plugin class decides how long a cooldown
// armed by this launch stays shut. Silent gets the configured TTL; EVERY other class
// gets 0 — the FOREVER gate.
//
// ⚠️ POSITIVE WHITELIST, NEVER A NEGATION. The TTL is granted only inside an
// `== Silent` branch. Writing this as `!= LikelyInteractive` — the shape
// backgroundAcquireAllowed uses one file over — would
// hand class Unknown a finite TTL, and nebius, tsh, oidc-login and pinniped all
// classify Unknown. Unknown is ALREADY allowed to launch in the
// background; the cooldown is its only brake. A negation-shaped exemption therefore
// returns the browser-popup storm at TTL cadence. exec_resolve_test.go
// carries a mutation check for exactly this rewrite.
//
// ⚠️ The nil guard is NOT defensive boilerplate. ClassifyExecPlugin(nil) returns
// Silent by construction (exec_plugin_classifier.go, "Row 16 of the matrix"), so a nil
// exec would fall INTO the whitelist and be handed a TTL.
//
// The >= NonInteractiveTimeout clamp lives here, in the consumer, rather than in
// CooldownTTL() or LifecycleConfig.Validate(): Validate() is never called on the
// embedded path, which is exactly the desktop path this apparatus serves. A knob of 0
// stays 0 — that is "disabled", not "too small".
//
// ⚠️ WHY THE CLAMP IS LOAD-BEARING — and NOT for the reason you may expect. It is NOT
// "the gate would lapse before the detect timer fires, so the timer would read 'not
// armed' and skip". That failure mode does not exist: armSignInDetectLocked's timer
// compares EPISODE GENERATIONS, never the gate. Do not delete this
// clamp on the grounds that the episode split made it obsolete — the split is what
// created the real hazard:
//
//	ttl < budget ⇒ the gate lapses at arm+ttl ⇒ the next background launch sees
//	wasGated=false ⇒ FRESH episode ⇒ markLaunchCooldown calls armSignInDetectLocked,
//	which STOPS the pending timer and re-arms it. Repeat every ttl. The timer is
//	restarted before it can ever complete a budget window, so the detect NEVER fires for a
//	Silent cluster — silently, and only when a background vector happens to tick
//	inside (ttl, budget), which makes it load-dependent and untestable by cadence.
//
// The clamp floor is ttl == budget, where the lapse and the timer coincide; the 60s
// default sits an order of magnitude above it, so the floor is only reachable by a
// hand-set knob. If that boundary ever needs margin, widen the clamp — do not remove it.
func (cm *ClusterManager) cooldownTTLForClass(exec *clientcmdapi.ExecConfig) time.Duration {
	if exec != nil && ClassifyExecPlugin(exec) == Silent {
		ttl := execauth.CooldownTTL()
		if budget := execauth.NonInteractiveTimeout(); ttl > 0 && ttl < budget {
			return budget
		}
		return ttl
	}
	return 0
}

// GetExecRestConfig returns a non-baked *rest.Config with creds injected into
// native fields per the call-site intent. Non-exec clusters skip exec-auth shaping
// but still get the caller credential. Runtime auth-failure routes
// through MapAuthFailure (errSignInExpired-joined → soft-hold); a config/build
// error returns synchronously (InvalidArgument at the caller), not as a 401.
//
// This is the TICK entry point — the config it returns carries no custom
// Dial and has file-based client certificates inlined, so client-go's
// tlsTransportCache can reuse one transport across rebuilds. Consumers whose
// client OUTLIVES the call must use GetExecRestConfigLongLived instead. Two
// holders stay on this entry point on purpose and follow a renewed certificate
// by its bytes: the ClientPool (sameClientCertificate) and a port-forward
// session (ClientCertificateRefresher).
func (cm *ClusterManager) GetExecRestConfig(ctx context.Context, contextName string, intent ExecIntent) (*rest.Config, error) {
	return cm.execRestConfig(ctx, contextName, intent, profileTick)
}

// GetExecRestConfigLongLived is GetExecRestConfig for consumers that build a
// client ONCE and hold it for the session: the informer dynamic client
// (informer/pool_informer.go buildSharedInformer, shared by create and revive),
// the no-timeout caller clientset (caller_credential.go) and a Helm operation's
// clients, which outlive the request that started it (service/helm_ops.go).
// Those three sites are the COMPLETE production inventory of this entry point.
//
// It keeps the explicitly configured TCP keepalive and keeps CertFile/KeyFile as
// paths so a rotated credential is picked up at handshake. The price is that such a
// config is never tlsTransportCache-cacheable — acceptable for a per-session build,
// which is exactly why this is an opt-in sibling and not the default.
func (cm *ClusterManager) GetExecRestConfigLongLived(ctx context.Context, contextName string, intent ExecIntent) (*rest.Config, error) {
	return cm.execRestConfig(ctx, contextName, intent, profileLongLived)
}

// execRestConfig is the shared body of the two exported entry points above. It owns
// the whole eager resolve sequence (steps 1-6 below) and is parameterised on exactly
// ONE axis the callers disagree about: the transport profile, which it forwards
// untouched to the raw builder. Everything downstream of the build — the M6 non-exec
// short-circuit, the disarm, the credential injection and the caller credential —
// is profile-agnostic by construction, which is why the two entry points can be
// one-line wrappers instead of copies. Unexported: the profile is a package-internal
// type, so the choice is made by naming an entry point, never by a caller argument.
func (cm *ClusterManager) execRestConfig(ctx context.Context, contextName string, intent ExecIntent, profile transportProfile) (*rest.Config, error) {
	// Visibility gate (access_gate.go): every per-user rest.Config
	// converges here, so a cluster hidden from the caller in ctx is refused
	// before any provider or kubeconfig work — with the missing-context error,
	// so it is indistinguishable from an absent context. Background
	// callers carry no identity and pass. The name is classified once and
	// served by that key (checkAccessKey).
	key, member := cm.AccessKey(contextName)
	if err := cm.checkAccessKey(ctx, contextName, key, member); err != nil {
		return nil, err
	}
	if !member {
		return nil, NewClusterNotFoundError(contextName)
	}

	// Direct kubeconfig and embedded contexts have exact-name priority
	// (AccessKey): only a name absent from that source is a remote key, and it
	// goes only to the provider — a provider that declines it leaves it not
	// found, never served from a kubeconfig context that appeared since.
	if key.Remote {
		if remoteConfig, handled, remoteErr := cm.remoteExecRestConfig(ctx, contextName, profile); remoteErr != nil || handled {
			return remoteConfig, remoteErr
		}
		return nil, NewClusterNotFoundError(contextName)
	}

	// 1. RAW pre-bake config (TLS survives). Sources directly via the shared raw
	//    helper — does NOT route through the background-tagged seam.
	rc, err := cm.rawRestConfigForContext(contextName, profile)
	if err != nil {
		return nil, err
	}

	// 2. Exec-auth short-circuit: a non-exec cluster (pod-SA/token/
	//    certificate, embedded) skips disarm, credential injection, and exec
	//    acquisition. Predicate IDENTICAL to wrapExecAuthIfBypass
	//    (cluster_client.go), so both paths agree on the exec boundary.
	//
	// In embedded mode rawRestConfigForContext returns
	// the SHARED cm.embeddedRestConfig pointer. Migrated background callers mutate
	// the result (restConfig.Timeout = ... in ValidateClusterHealth / probe /
	// NewDiscoveryClient), so handing back the shared pointer races two
	// concurrent validators (-race: processClusterChangesParallel). Return a SHALLOW
	// copy so a caller's scalar/field mutation never touches the cached config —
	// applyCallerCredential copies only when the extension acts as the caller.
	if rc == nil {
		return nil, nil
	}
	if rc.ExecProvider == nil || !shouldBypassBuiltinAuth(ClassifyExecPlugin(rc.ExecProvider)) {
		clone := *rc
		return cm.applyCallerCredential(ctx, contextName, &clone)
	}

	// 3. Map intent → gate flags.
	gate := cm.gateForIntent(contextName, rc.ExecProvider, intent)

	// 4. Per-cluster single-flight: key by CLUSTER only, NOT
	//    by InteractiveMode, so user+background acquires for the same cluster
	//    collapse to ONE launch. buildAuthCluster runs while ExecProvider is STILL
	//    non-nil (feeds KUBERNETES_EXEC_INFO for aws-iam/gke plugins).
	res, err, _ := cm.execResolveSF.Do(contextName, func() (_ any, doErr error) {
		// Mark the
		// owner Acquiring on entry to the eager-resolve single-flight — this is THE
		// producer of the Acquiring phase the transition table documents. Keyed on
		// the cluster (one launch per cluster). Does NOT pause anything
		// (IsBackgroundPaused ignores Acquiring) and the no-downgrade guard inside
		// OnResolveStart keeps an armed NeedsAuth episode red (a re-auth launch must
		// not look "Acquiring"). OnSuccess/OnAuthFailure clear it so it never sticks.
		cm.OnResolveStart(contextName)
		// A killed/aborted Do must NOT leave the owner stuck Acquiring.
		// MapAuthFailure (cluster_client.go) only WRAPS — it drives no transition.
		// Classify the Do-return error to the correct TERMINAL transition here, in-Do, so
		// the owner always leaves Acquiring on an error exit.
		// rc.ExecProvider is read when the deferred call runs — still inside Do, before
		// the step-5 disarm below — so the class read sees the armed plugin config.
		defer func() { cm.settleAcquiringOnError(contextName, rc.ExecProvider, doErr) }()
		cluster, berr := buildAuthCluster(rc, rc.ExecProvider)
		if berr != nil {
			return nil, berr
		}
		// The engine builds the
		// cooldown overlay + on-silent-success recovery INTERNALLY from the
		// CooldownOpts (cooldownClosures); the class gate (acquireAllowed)
		// already came from gateForIntent above.
		return cm.execAuthEngine.GetCredsEager(ctx, gate.interactive, gate.acquireAllowed, contextName, rc.ExecProvider, cluster, execauth.CooldownOpts{
			RespectCooldown: gate.respectCooldown,
			GateCooldown:    gate.gateCooldown,
			TTL:             gate.cooldownTTL,
			// Only a plugin that never prompts may launch at lowered priority:
			// one that can open a browser would pass the priority on to it.
			SilentClass: ClassifyExecPlugin(rc.ExecProvider) == Silent,
		})
	})
	if err != nil {
		// Runtime auth-fail → Unauthenticated/NeedsAuth via MapAuthFailure (joins
		// errSignInExpired; informer soft-hold + avoidance hold).
		return nil, cm.MapAuthFailure(err, contextName)
	}
	eager := res.(*execauth.EagerCreds)

	// Capture the plugin config for the 401-RT class read BEFORE disarm (step 5
	// nils rc.ExecProvider). ClassifyExecPlugin needs it to decide silent-re-resolve
	// vs surface-401.
	execCfgForRT := rc.ExecProvider

	// 5. Disarm ExecProvider FIRST (InstallOnRestConfig inv-1 preserved — keeps
	//    NewForConfig from re-wiring the unkillable built-in). MUST precede inject.
	rc.ExecProvider = nil

	// 6. Inject per mode.
	cm.injectEagerCreds(rc, contextName, eager, gate.acquireAllowed, execCfgForRT)

	// 7. Copy → caller credential (the SECOND half of disarm→inject→copy→act).
	//    MUST run AFTER disarm (step 5) + inject (step 6): omitting it would
	//    send the user-path consumers' requests with Scout's own credential
	//    = server-OIDC security break. applyCallerCredential owns copy+act.
	return cm.applyCallerCredential(ctx, contextName, rc)
}

// remoteExecRestConfig is the remote-provider leg of execRestConfig, offered only
// a remote key (a name absent from the kubeconfig/embedded source). handled=false
// with a nil error means the provider declined; the caller answers not found.
// A handled config is cloned before wrapping so the provider's own instance is never
// mutated, and it receives the same contextual wrap + caller credential as the
// kubeconfig path.
func (cm *ClusterManager) remoteExecRestConfig(ctx context.Context, contextName string, profile transportProfile) (*rest.Config, bool, error) {
	remoteConfig, handled, remoteErr := cm.resolveRemoteRestConfig(ctx, contextName, profile)
	if remoteErr != nil {
		return nil, false, remoteErr
	}
	if !handled {
		return nil, false, nil
	}
	if remoteConfig == nil {
		return nil, true, fmt.Errorf("remote rest config provider handled %q without a config", contextName)
	}
	clone := rest.CopyConfig(remoteConfig)
	clone.WrapTransport = transport.Wrappers(
		clone.WrapTransport,
		cm.contextualTransportWrapper(contextName),
	)
	adapted, err := cm.applyCallerCredential(ctx, contextName, clone)
	if err != nil {
		return nil, true, err
	}
	return adapted, true, nil
}

// settleAcquiringOnError drives the terminal auth-state transition for an eager
// resolve that left the single-flight with doErr, so the owner never stays stuck
// Acquiring. execCfg is the still-armed plugin config (pre-disarm); it
// decides the Silent class for OnAuthFailure. A nil doErr is a no-op: on success the
// resolver/probe drives OnSuccess.
func (cm *ClusterManager) settleAcquiringOnError(contextName string, execCfg *clientcmdapi.ExecConfig, doErr error) {
	if doErr == nil {
		return // success → the resolver/probe drives OnSuccess; nothing to clear
	}
	switch {
	case IsSignInExpired(doErr):
		// Genuine sign-in expiry → arm NeedsAuth (class-aware; classSilent from
		// the gate). OnResolveStart's no-downgrade guard then keeps it red.
		cm.OnAuthFailure(contextName, true, ClassifyExecPlugin(execCfg) == Silent)
	case errors.Is(doErr, context.Canceled):
		// Supersede-kill (CancelAllForCluster) on a reconnect → NEUTRAL clear, NOT
		// NeedsAuth: the probe's fresh Do (post-Forget) must be able to re-enter
		// Acquiring. Arming NeedsAuth here would trip the no-downgrade guard
		// (cluster_auth_state.go) and wrongly stick the cluster red on a
		// reconnect that is about to succeed.
		cm.ClearAcquiring(contextName)
	default:
		// Any other error (config/build) → also clear Acquiring so it never sticks.
		cm.ClearAcquiring(contextName)
	}
}

// injectEagerCreds is step 6 of execRestConfig: it installs the eager credentials
// on the ALREADY-DISARMED rc (step 5 must have nil'd ExecProvider first). execCfgForRT
// is the plugin config captured before that disarm, needed by the 401-RT class read.
func (cm *ClusterManager) injectEagerCreds(rc *rest.Config, contextName string, eager *execauth.EagerCreds, acquireAllowed bool, execCfgForRT *clientcmdapi.ExecConfig) {
	if cert := eager.CertData(); cert != nil {
		// cert mode: native CertData/KeyData. No force-SPDY; cert expiry rides the
		// EXISTING informer suspend→revive. Rotation-survival is an
		// accepted trade-off (works AT ATTACH; mid-session rotation drops the
		// live session until revive).
		rc.CertData = cert.CertData
		rc.KeyData = cert.KeyData
	} else {
		// token mode: dynamic injector reading Scout's live cred cache on EACH
		// request (a pooled client stays valid across rotation; a literal token
		// would stale), CHAINED with the Scout-side class-aware 401-RT, AND chained
		// with the per-cluster contextual transport so
		// per-cluster error logging is NOT lost — applies to every token-mode consumer,
		// both the long-lived consumers AND data-plane exec/PF (closes
		// the data-plane observability gap). Cert mode preserves the wrap
		// by not touching WrapTransport. transport.Wrappers composes in order: the
		// tokenInjector is innermost-applied; the contextual wrap is OUTERMOST (it sees
		// the final response/error for logging). transport.New applies these via
		// HTTPWrappersForConfig; the fork-baked RT is never installed.
		rc.WrapTransport = transport.Wrappers(
			cm.tokenInjector(contextName, eager, acquireAllowed),
			cm.scoutAuth401RT(contextName, eager, execCfgForRT),
			cm.contextualTransportWrapper(contextName),
		)
	}
}

// contextualTransportWrapper returns a WrapperFunc that wraps the round-tripper in
// the per-cluster NewContextualTransport (HTTP error logging with cluster context).
// It is chained as the OUTERMOST layer of the eager token-mode WrapTransport
// so per-cluster error logging survives the eager token build —
// the lazy fork-baked path used to bake this wrap; the eager token path now composes
// it explicitly. Cert mode preserves the wrap set by rawRestConfigForContext (it does
// not touch WrapTransport), so only the token path needs this chain.
func (cm *ClusterManager) contextualTransportWrapper(contextName string) transport.WrapperFunc {
	return func(rt http.RoundTripper) http.RoundTripper {
		return NewContextualTransport(rt, contextName, cm.logger)
	}
}

// tokenInjector returns a WrapperFunc that, on EACH request, reads the live cached
// token from the eager Authenticator and sets the Bearer header. It calls
// the fork single-flight read which returns the cached token WITHOUT a launch when
// fresh (so a pooled client picks up a rotated token transparently) and silently
// re-mints only when expired AND the gate allows it. If a user already set an
// Authorization header (e.g. kubectl --token), it is left untouched — mirrors the
// fork roundTripper's precedence.
func (cm *ClusterManager) tokenInjector(contextName string, eager *execauth.EagerCreds, acquireAllowed bool) transport.WrapperFunc {
	return func(base http.RoundTripper) http.RoundTripper {
		return &execTokenInjector{
			cm:             cm,
			contextName:    contextName,
			eager:          eager,
			acquireAllowed: acquireAllowed,
			base:           base,
		}
	}
}

type execTokenInjector struct {
	cm             *ClusterManager
	contextName    string
	eager          *execauth.EagerCreds
	acquireAllowed bool
	base           http.RoundTripper
}

func (t *execTokenInjector) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "" {
		return t.base.RoundTrip(req)
	}
	// EagerCreds.Refresh rebuilds the
	// cooldown overlay + recovery internally from its stored engine + respectCooldown.
	// Cache-fresh read returns without a launch; expired triggers a gated silent
	// re-mint. The gate (acquireAllowed + cooldown) prevents a background browser.
	cred, err := t.eager.Refresh(t.acquireAllowed)
	if err == nil && cred.Token != "" {
		// Shallow-clone the request + its header so we never mutate the caller's
		// shared *http.Request (the client may reuse it across retries).
		r2 := req.Clone(req.Context())
		r2.Header.Set("Authorization", "Bearer "+cred.Token)
		req = r2
	}
	// On a read error (e.g. ErrAcquireDisallowed) proceed without the header: the
	// server returns 401 and scoutAuth401RT applies the class-aware policy. This
	// keeps the no-acquire gate intact on the eager path.
	return t.base.RoundTrip(req)
}

func (t *execTokenInjector) WrappedRoundTripper() http.RoundTripper { return t.base }

// scoutAuth401RT returns a WrapperFunc that, on a 401 response, consults the plugin
// class (ClassifyExecPlugin) and:
//   - Silent              → eager silent re-resolve, then RETRIES the request inline
//     once with the freshly-minted token (the watch lives, no NeedsAuth, no
//     cooldown-stick). The retry inherits the caller's context and carries no
//     deadline of its own, so the retried response's body stays readable after
//     RoundTrip returns, exactly as the first attempt's would.
//   - LikelyInteractive/Unknown → do NOT re-resolve (would browser on the background);
//     surface the 401 so MapAuthFailure (the consumer's error
//     path) maps it to errSignInExpired.
//
// A bodied request is retried only when it can be rewound: the body is replayed via
// req.GetBody, and a request with a non-nil Body but no GetBody is NOT retried — its
// 401 is surfaced with the body intact rather than replayed empty.
//
// This is the ONLY 401 path on the data plane: the fork's own
// next-request refresh was removed — see the NOTE in execfork/exec.go.
func (cm *ClusterManager) scoutAuth401RT(contextName string, eager *execauth.EagerCreds, exec *clientcmdapi.ExecConfig) transport.WrapperFunc {
	return func(base http.RoundTripper) http.RoundTripper {
		return &execScout401RT{
			cm:          cm,
			contextName: contextName,
			eager:       eager,
			exec:        exec,
			base:        base,
			// Classify ONCE, at build time, because the answer decides whether
			// every request pays for a credential-generation snapshot — not just the
			// rare 401. The ExecConfig is fixed for the life of this round-tripper.
			isSilent: ClassifyExecPlugin(exec) == Silent,
		}
	}
}

type execScout401RT struct {
	cm          *ClusterManager
	contextName string
	eager       *execauth.EagerCreds
	exec        *clientcmdapi.ExecConfig
	base        http.RoundTripper
	isSilent    bool
}

func (r *execScout401RT) RoundTrip(req *http.Request) (*http.Response, error) {
	// Snapshot the credential generation BEFORE the request. On a 401 it tells
	// MarkRejected whether the 401 was about the credentials still in the cache — the
	// round-tripper cannot know which token actually went out, because the injector
	// sits BELOW it and sets the header on its own clone (exec_resolve.go
	// tokenInjector). Silent-only: the mark is Silent-only too, so a non-Silent
	// cluster must not pay a mutex acquisition per request for it.
	var sentGen uint64
	if r.isSilent {
		sentGen = r.eager.CredGeneration()
	}
	res, err := r.base.RoundTrip(req)
	if err != nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		return res, err
	}
	// 401: class-aware re-resolve. Only the Silent class may silently re-mint on the
	// data path — LikelyInteractive/Unknown would open a browser, so we surface the
	// 401 unchanged (the NeedsAuth path consumes it).
	if !r.isSilent {
		return res, nil
	}
	// The server just refused these credentials. Record that, so the resolve
	// below (and every later one until the plugin produces a different token) re-runs
	// the plugin instead of being served the same rejected token from cache — which
	// is what made a cluster sit red for up to an hour while kubectl answered 200.
	// True only on the EDGE, so the log line marks the start of an episode rather
	// than repeating on every request of it.
	if r.eager.MarkRejected(sentGen) {
		r.cm.logger.TypedWithFields(logpkg.LogTypeAuth, map[string]any{
			"cluster": r.contextName,
		}).Info("execauth: API rejected the cached credentials — forcing a re-mint")
	}
	// Silent re-resolve. Force-allow the acquire (a Silent plugin never opens a
	// browser; the cooldown overlay still applies via the gate).
	// Refresh rebuilds them internally from
	// respectCooldown (stored on the EagerCreds at resolve time).
	//
	// ⚠️ The retry below stays UNCONDITIONAL. Suppressing it when the token did
	// not change looks like an obvious saving — the same token will be refused again —
	// but it also removes the one free retry that rescues a TRANSIENT 401 (apiserver
	// restart, a race with rotation), turning it into a red cluster. One wasted
	// request is the cheaper side of that trade.
	if _, rerr := r.eager.Refresh(true); rerr != nil {
		r.cm.logger.TypedWithFields(logpkg.LogTypeAuth, map[string]any{
			"cluster": r.contextName,
		}).Debug("execauth: eager 401 silent re-resolve failed — surfacing 401")
		return res, nil
	}
	// ORDERING IS LOAD-BEARING: the retry request is built BEFORE
	// drainAndClose, because every refuse-to-retry exit below surfaces `res` to the
	// caller and drainAndClose destroys that 401 body.
	//
	// req.Clone reuses the ALREADY-CONSUMED req.Body, so a bodied request with no
	// rewind hook would be retried EMPTY — a silently truncated eviction/apply against
	// the API server. Refuse the retry and surface the honest 401 instead.
	if req.Body != nil && req.GetBody == nil {
		r.cm.logger.TypedWithFields(logpkg.LogTypeAuth, map[string]any{
			"cluster": r.contextName,
		}).Debug("execauth: 401 on a bodied request with no GetBody — surfacing 401 unretried")
		return res, nil
	}
	// The retry inherits req.Context() DIRECTLY. A derived context here
	// was cancelled by `defer cancel()` the moment RoundTrip returned, killing the body
	// the caller was about to read; and since this RT also wraps SPDY exec/port-forward
	// and long-lived watches, ANY live deadline over a retried body is a session-killer.
	// The retried response now lives exactly as long as the first attempt's would have.
	retryReq := req.Clone(req.Context())
	if req.GetBody != nil {
		body, gerr := req.GetBody()
		if gerr != nil {
			r.cm.logger.TypedWithFields(logpkg.LogTypeAuth, map[string]any{
				"cluster": r.contextName,
			}).Debug("execauth: 401 retry body rewind failed — surfacing 401 unretried")
			return res, nil
		}
		retryReq.Body = body
	}
	// Retry once with the freshly-minted token (tokenInjector reads the new cached
	// token). Drain+close the 401 body first so the connection can be reused — past
	// this point no path surfaces `res` to the caller.
	drainAndClose(res)
	return r.base.RoundTrip(retryReq)
}

func (r *execScout401RT) WrappedRoundTripper() http.RoundTripper { return r.base }

// drainAndClose drains + closes a response body so the underlying connection can
// be reused for the retry (a 401 body is small; bounded copy to io.Discard).
func drainAndClose(res *http.Response) {
	if res == nil || res.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	_ = res.Body.Close()
}

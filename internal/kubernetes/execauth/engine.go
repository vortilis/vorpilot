// engine.go — ScoutEngine: the per-ClusterManager owner of the vendored
// execfork credential authenticator + bounded kill-context.
//
// Why this exists: the execfork fork is a faithful client-go exec
// authenticator (request construction, interactivity, v1/v1beta1, cluster
// info, parse/validate, NATIVE 401-refresh) patched with exactly ONE thing — a
// ctx-killable subprocess launch. The Engine is the Scout glue that drives
// the fork: it owns the kill-context (so a plugin can be SIGKILLed on CM
// teardown), the timeout policy (interactive vs non-interactive), and the
// per-CM fork cache (multi-tenancy — NOT the deleted process-global cache).
//
// Eager model (the auth path): GetCredsEager runs the plugin NOW under
// the engine's ctx-killable launch plumbing and returns EagerCreds (a resolved
// token or static cert PEM) for the Scout layer to inject into NATIVE rest.Config
// fields (token via a dynamic injector, cert via CertData/KeyData) — exec_resolve.go.
// The fork-baked lazy installer (WrapperFor → Authenticator.InstallOnRestConfig, the
// old PATCHES P6 roundTripper with native next-request 401-refresh) was DELETED;
// reactive token refresh is now the Scout-side class-aware 401-RT. Config errors
// (nil cfg, bad cluster conversion, unknown apiVersion) surface SYNCHRONOUSLY at
// GetCredsEager → errors.Join(ErrInvalidConfig, …); the caller maps them to
// InvalidArgument. Runtime auth failures (plugin exit, 401 from kube, timeout-kill)
// are classified later in ValidateClusterHealth, not here.
//
// Lifetime / kill model:
//   - Parent ctx = cm.ctx (the long-lived CM context). cm.ctx is NOT cancelled
//     by ClusterManager.Stop() (its doc-comment says so explicitly), so the
//     Engine derives its OWN cancellable engineCtx from cm.ctx and exposes
//     Shutdown() = engineCancel(). Stop() calls Shutdown() to SIGKILL in-flight
//     plugins. Kill granularity is per-CM (whole CM teardown) —
//     Scout has no per-cluster removal seam.
//   - The plugin SUBPROCESS is killed by a FRESH context.WithTimeout(engineCtx,
//     dur) derived inside the SetNewCmd closure on EVERY launch (one launch =
//     one refreshCredsLocked). The closure is set-if-nil under the
//     Authenticator's mutex (the fork caches + reuses the Authenticator across
//     refreshes; baking a per-refresh ctx would reuse a stale/expired one).
//     The fork's native roundTripper.RoundTrip calls getCreds→refreshCredsLocked
//     exactly where Token() did, so SetNewCmd still governs every subprocess.
//   - Cancelling one request must NOT kill the shared process for other
//     waiters: that is why the kill-ctx is engine-owned, not request-owned.
//
// PER-CLUSTER timeout-kill marker: because
// the engine no longer calls Token() synchronously, it can no longer attach
// context.DeadlineExceeded to the surfaced error — the kill now happens deep
// inside the fork RT and surfaces as a plain "getting credentials: exec: …
// exit code -1" string (exec.go), INDISTINGUISHABLE from a normal non-zero
// plugin exit. To preserve the committed signInExpiredMessage UX on
// timeout-kill, the engine records WHY the per-launch ctx fired (deadline vs
// engine-shutdown) inside the SetNewCmd c.Cancel hook, KEYED BY contextName.
// It MUST be PER-CLUSTER (a guarded map[string]bool), NOT a single per-Engine
// atomic.Bool: the Engine is per-CM and validateAllClusters runs a bounded
// worker pool that validates MANY clusters of the same CM concurrently; a
// global flag would cross-talk (B reads A's kill → false positive; consume-
// after-read steals the signal → false negative). ValidateClusterHealth
// consults LastKillWasTimeout(clusterID) (consume-on-read) to map timeout-kill
// → signInExpiredMessage.
//
// Logging: Typed*/LogTypeAuth (the vendored fork keeps klog, bridged to
// LogTypeKubernetes via pkg/logger/klog_bridge.go).
package execauth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"

	clientauthentication "k8s.io/client-go/pkg/apis/clientauthentication"
	clientauthv1 "k8s.io/client-go/pkg/apis/clientauthentication/v1"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/kubernetes/execfork"
	"vortilis.com/vorpilot/pkg/logger"
)

// Engine owns the per-ClusterManager execfork authenticator cache, a bounded
// kill-context, the interactive/non-interactive timeout policy, and a
// per-cluster timeout-kill marker map. One Engine per ClusterManager
// (multi-tenancy boundary). All methods are goroutine-safe (the fork cache +
// Authenticator carry their own mutexes; the marker map is guarded by killMu).
type Engine struct {
	cache        *execfork.Cache
	engineCtx    context.Context
	engineCancel context.CancelFunc

	interactiveTimeout    time.Duration
	nonInteractiveTimeout time.Duration
	killGrace             time.Duration

	// remintInterval is the rate limit for re-minting credentials the API server
	// REJECTED (execfork patch P12). Installed onto every Authenticator
	// by installLaunchPlumbing. Zero (no WithRemintInterval option) leaves the
	// apparatus off and fork behaviour byte-for-byte upstream, which is what keeps
	// the ~20 test call sites of NewEngine unchanged.
	remintInterval time.Duration

	// now is the engine's clock seam. Production never sets it —
	// NewEngine defaults it to time.Now; tests inject a controllable clock via
	// WithClock so the cooldown-TTL boundary is asserted without a real-time sleep.
	//
	// It is written ONCE, in NewEngine (literal, then the EngineOption loop), and
	// never mutated afterwards, so it needs no mutex. That is the deliberate
	// exception to the lock-everything-mutated rule, which applies to the per-cluster maps below
	// BECAUSE those are mutated at runtime; a lock here would imply a mutability
	// that does not exist.
	//
	// ⚠️ HONEST LIMIT: this does NOT make the early-detect path deterministic.
	// armSignInDetectLocked schedules with time.AfterFunc, which is not routed
	// through this seam and stays on the real clock.
	now func() time.Time

	// killMu guards timeoutKills, cooldowns AND cooldownGens. timeoutKills records,
	// keyed by contextName (= clusterID), whether the LAST per-launch ctx for that
	// cluster fired due to context.DeadlineExceeded (a timeout-kill) rather than
	// engine shutdown. PER-CLUSTER (not a global flag) so concurrent validation of
	// sibling clusters on the same CM does not cross-talk.
	//
	// cooldowns is the per-cluster behavioral GATE: set
	// ON-LAUNCH via markLaunchCooldown (the SetNewCmd closure), NOT on the
	// timeout-kill (the kill fires at the uniform 300s ceiling, too late to cap a
	// per-tick storm, so the arm is decoupled from the kill). While a cluster is
	// gated, backgroundAcquireAllowed refuses further background plugin launches, so
	// a dead-session exec plugin cannot re-open a browser every tick — the live
	// browser-tab count caps at 1. Opened by a silent-success refresh (the fork's
	// clearOnSuccess closure), by ProbeCluster success (ClearCooldown), or by
	// ForgetCluster.
	//
	// The stored value is a DEADLINE, not a flag. Three states, decided in
	// ONE place (inCooldownLocked): key absent = not gated; the zero time.Time =
	// FOREVER, shut until an explicit clear (the original behaviour, what every
	// non-Silent class gets); a non-zero instant = shut until then, on the injected
	// clock. Never compare against the map directly — ask the predicate.
	//
	// cooldownGens is the per-cluster EPISODE marker. An EPISODE is
	// "this cluster's session died and has not recovered". The GATE is "background
	// launches are refused right now". One bool used to answer both, because
	// they had the same lifetime; they no longer do, and conflating them costs two
	// guarantees:
	//   - the fire-once-per-episode contract — a re-launch inside a live
	//     episode must NOT re-arm the detect timer, or the user's own ProbeCluster
	//     re-auth re-fires SoftHoldOnSignInExpired mid-recovery (suspend↔resume
	//     flapping). Pinned by TestSignInDetect_FireOncePerEpisode, which must pass
	//     UNCHANGED;
	//   - the once-per-episode WARN below, which a gate-keyed read would
	//     re-emit on every gate refresh.
	//
	// The counter is bumped at every episode BOUNDARY — on open (a fresh arm in
	// markLaunchCooldown) and on close (ClearCooldown). A timer armed at generation
	// G therefore fires only while the live generation is still G, which is what
	// makes a stale AfterFunc goroutine — one already past its Stop() and blocked on
	// killMu — harmless. Same pattern as execfork's credGen (PATCHES.md).
	//
	// cooldownGens is per-cluster state MUTATED at runtime, so it
	// lives under the SAME killMu as its siblings, never an atomic beside a mutated
	// map. Growth is bounded by cluster count and pruned in ForgetCluster.
	// Lock order unchanged: killMu stays a leaf.
	killMu       sync.Mutex
	timeoutKills map[string]bool
	cooldowns    map[string]time.Time
	cooldownGens map[string]uint64

	// signInTimers + onSignInExpired drive the EARLY sign-in-expiry detect:
	// a per-cluster timer armed on-launch (alongside the cooldown,
	// in markLaunchCooldown). If the cooldown is STILL armed when it fires after
	// signInDetectBudget (= nonInteractiveTimeout — a healthy silent refresh would
	// have cleared it via ClearCooldown first), it invokes onSignInExpired so Scout
	// soft-holds + reds the cluster ~budget after expiry, instead of waiting for the
	// data-plane RPC that is blocked behind the in-flight 300s launch. Both are
	// guarded by killMu (siblings of cooldowns). onSignInExpired is the Scout-layer
	// callback (set once via SetOnSignInExpired); nil = detector disabled (tests /
	// embedded / pre-wire).
	signInTimers    map[string]*time.Timer
	onSignInExpired func(contextName string)

	// onSilentSuccess is the RECOVERY twin of onSignInExpired:
	// invoked when a background silent re-mint SUCCEEDS (the fork's clearOnSuccess
	// seam), so Scout can un-pause + green a cluster the early-detect timer
	// soft-held WITHOUT an explicit ProbeCluster click. Set once via
	// SetOnSilentSuccess, right after NewEngine. nil leaves the recovery unwired
	// (tests / embedded). This recovery used to be driven by a per-acquire
	// clearOnSuccess closure built in the Scout layer; that closure plumbing was
	// removed and the recovery re-homed here as
	// an engine-level callback — the SAME callback discipline as onSignInExpired,
	// no execfork→execauth import cycle. The engine builds the fork's clearOnSuccess
	// closure internally (cooldownClosures) and fires onSilentSuccess from it.
	// Guarded by killMu (sibling of onSignInExpired).
	onSilentSuccess func(contextName string)

	// signMu guards liveLaunches + nextLaunchID. liveLaunches holds — keyed by
	// contextName (= clusterID), then by a monotonic launchID — the cancel func of
	// EVERY in-flight plugin launch for that cluster, across ALL classes (A_bg
	// background, A_data data-path, A_probe explicit-reconnect — distinct fork
	// authenticators because InteractiveMode is in the cache key).
	// A launch registers
	// in the UNIVERSAL SetNewCmd closure (installLaunchPlumbing) — the ONE chokepoint
	// EVERY launch path traverses: the eager engine.GetCredsEager resolve, the
	// EagerCreds.Refresh 401 re-mint (fired from the RoundTripper, OUTSIDE
	// execResolveSF.Do), AND the lazy WrapperFor fork-RT (refreshCredsLocked→a.newCmd).
	// It DEREGISTERS via the fork's onLaunchDone completion callback, which is
	// engine-owned deregister plumbing (it is the only prompt, leak-free
	// completion seam for the lazy fork-RT path — c.Cancel never fires on a clean
	// cmd.Run() success). The fork's onLaunchDone hook does not DRIVE the registry;
	// it is plain engine plumbing.
	// onLaunchDone fires on every refreshCredsLocked return (success or error, promptly
	// under a.mu — not at the dur deadline).
	// CancelAllForCluster reads this to SIGKILL every live
	// launch for a cluster on an explicit user reconnect. cancel() is invoked
	// OUTSIDE signMu (collect-under-lock, invoke-outside-lock) to avoid inversion
	// with the fork a.mu. Independent of killMu/the fork a.mu. Bounded: each inner
	// map self-cleans to empty on launch completion; ForgetCluster drops the key.
	// The value carries the launch's trace metadata alongside its cancel, so
	// the completion sites can report how long the plugin actually ran, its PID and
	// its exit code. Before this the registry held a bare CancelFunc and the only
	// launch signal in the log was the cooldown line at launch time — plugin
	// lifetimes had to be reconstructed from whatever the plugin itself happened to
	// print on stderr.
	signMu       sync.Mutex
	liveLaunches map[string]map[uint64]*liveLaunch
	nextLaunchID uint64

	// reaperMarker is the per-Engine-instance value of the durable
	// SCOUT_EXEC_REAPER_MARKER env var stamped onto EVERY fork plugin launch
	// The OS-reaper (exec_reaper.go) enumerates marked processes
	// from /proc/<pid>/environ (Linux) / ps (macOS) / toolhelp (Windows) and kills
	// abandoned subtrees — it survives a Scout restart (in-memory liveLaunches does
	// NOT). Stable for the process lifetime so it does not fragment the fork cache
	// (the marker value is constant across launches); per-instance so a sibling
	// Scout instance's launches are distinguishable (multi-tenancy readiness). Set
	// once at NewEngine; read-only thereafter (no mutex needed).
	reaperMarker string

	// launchSlots bounds how many exec-plugin launches may run their startup window
	// at once; nil = no limit. launchMaxHold caps how long ONE launch may hold
	// a slot — zero means "for the plugin's whole life", which NewEngine tolerates only
	// when launchSlots is nil. priorityAcquires counts in-flight user-driven resolves
	// per cluster, and a launch made while that count is above zero bypasses the limit
	// so a person's own sign-in never queues behind the background sweep.
	//
	// Rationale, the max-hold trade-off and the invariants that must survive future
	// edits all live in engine_launch_slots.go. Two are worth repeating right here,
	// because they are what someone editing this struct could plausibly get wrong:
	// NEVER close launchSlots (a send to a closed channel panics — under the fork's
	// a.mu, taking the cluster's data plane with it), and len(launchSlots) is NOT the
	// live-plugin count (a max-hold release frees the slot while the process runs on;
	// liveLaunches remains the only record, and the only kill handle).
	//
	// priorityMu is its own lock rather than killMu/signMu: both of those are taken
	// while the fork's a.mu is held, and this map is read from that same closure.
	launchSlots      chan struct{}
	launchMaxHold    time.Duration
	priorityMu       sync.Mutex
	priorityAcquires map[string]int

	// lowPriorityLaunches lowers background launches' scheduling priority
	// (engine_launch_priority.go). Set once at NewEngine; read-only thereafter.
	lowPriorityLaunches bool

	log TypedLogger
}

// reaperMarkerKey is the env-var name of the durable launch marker the OS-reaper
// keys on. Defined ONCE here and consumed by BOTH the injector
// (effConfigForLaunch) and the reaper scanner (exec_reaper_{unix,windows}.go) —
// no duplicated string literal.
const reaperMarkerKey = "SCOUT_EXEC_REAPER_MARKER"

// NewEngine builds a per-CM Engine. parent MUST be the long-lived CM context
// (cm.ctx) so the engine outlives individual Start()/Stop() cycles; the engine
// derives its own cancellable child so Shutdown() can SIGKILL in-flight plugins
// WITHOUT depending on the parent being cancelled (it is not — see cluster.go
// Stop doc). All durations are caller-supplied (no hardcoded values —
// pass InteractiveTimeout()/NonInteractiveTimeout()/
// KillGrace()). log may be nil (falls back to a no-op logger).
//
// opts is variadic so existing NewEngine call sites keep compiling untouched.
// Without options the engine behaves exactly as it did before: no launch
// limit, not one extra allocation or synchronisation point per launch.
// WithRemintInterval sets the rate limit for re-minting credentials the API server
// REJECTED (execfork patch P12). Omitted → zero → the apparatus stays
// off and the fork behaves exactly as it did before P12, which is what lets the
// existing NewEngine call sites stay untouched.
//
// Lives here rather than in engine_launch_slots.go: that file owns the launch
// concurrency limiter, and this is a different limiter on a different axis.
func WithRemintInterval(d time.Duration) EngineOption {
	return func(e *Engine) { e.remintInterval = d }
}

func NewEngine(parent context.Context, interactiveTimeout, nonInteractiveTimeout, killGrace time.Duration, log TypedLogger, opts ...EngineOption) *Engine {
	if parent == nil {
		parent = context.Background()
	}
	if log == nil {
		log = noopLogger{}
	}
	engineCtx, engineCancel := context.WithCancel(parent)
	e := &Engine{
		cache:                 execfork.NewCache(),
		engineCtx:             engineCtx,
		engineCancel:          engineCancel,
		interactiveTimeout:    interactiveTimeout,
		nonInteractiveTimeout: nonInteractiveTimeout,
		killGrace:             killGrace,
		timeoutKills:          map[string]bool{},
		cooldowns:             map[string]time.Time{},
		cooldownGens:          map[string]uint64{},
		now:                   time.Now,
		signInTimers:          map[string]*time.Timer{},
		liveLaunches:          map[string]map[uint64]*liveLaunch{},
		// nextLaunchID zero-values to 0; first launch gets ID 1 (pre-increment).
		// Per-instance durable reaper marker. pid+launch-nanos is stable for
		// the process lifetime (no fork-cache fragmentation) and distinguishes this
		// Scout instance's exec-plugin descendants from another instance's.
		reaperMarker:     "scout-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36),
		priorityAcquires: map[string]int{},
		log:              log,
	}
	for _, opt := range opts {
		opt(e)
	}
	// ⚠️ A width without a max-hold is the one combination that must never ship, and
	// it is reachable from the environment (getEnvInt returns a literal 0 for
	// SCOUT_EXEC_AUTH_LAUNCH_SLOT_MAX_HOLD_SECONDS=0). It gives the worst of both
	// worlds: head-of-line blocking returns, AND any lost release stops healing, so
	// capacity ratchets down to zero and the final state is a sender blocked forever
	// while holding the fork's a.mu — which takes the cluster's data plane with it.
	// Force the default window rather than honour the pair.
	if e.launchSlots != nil && e.launchMaxHold <= 0 {
		e.launchMaxHold = LaunchSlotMaxHold()
		e.log.TypedWarnf(logger.LogTypeAuth,
			"execauth: launch limit armed without a max-hold; forcing %s (a slot held for a plugin's whole life head-of-line-blocks every cluster)",
			e.launchMaxHold)
	}
	if e.launchSlots != nil {
		// One line per engine, and the only place runtime.NumCPU() reaches the log:
		// picking a width is guesswork without knowing how many cores the box has.
		e.log.TypedInfo(logger.LogTypeAuth,
			fmt.Sprintf("execauth: launch slots enabled (width=%d, max_hold_ms=%d, cpus=%d)",
				cap(e.launchSlots), e.launchMaxHold.Milliseconds(), runtime.NumCPU()))
	}
	return e
}

// NOTE: WrapperFor — the LAZY installer that returned the fork's
// Authenticator.InstallOnRestConfig (P6) for the wrap-helper to bake onto a
// rest.Config — was DELETED. Credential resolution is now EAGER only: the Scout
// layer calls GetCredsEager (below), which runs the plugin NOW and returns
// EagerCreds for injection into native rest.Config fields (token via injector,
// cert via static CertData/KeyData). The shared launch plumbing
// (cooldownClosures / toInternalCluster / effConfigForLaunch / NewAuthenticator /
// installLaunchPlumbing) survives — GetCredsEager drives it identically.

// installLaunchPlumbing installs the ctx-killable command factory + per-launch
// completion callback on a fork Authenticator. Extracted from WrapperFor
// so the lazy WrapperFor path and the eager GetCredsEager path share
// the EXACT SAME kill / cooldown / orphan-safety plumbing — markLaunchCooldown
// is called from ONLY this one site, and registerLaunch/deregisterLaunch
// (registry register at this universal SetNewCmd chokepoint +
// onLaunchDone-driven deregister as engine-owned plumbing)
// stay unconditional. dur is the uniform per-launch kill deadline
// (e.interactiveTimeout, 300s). Set-if-nil under a.mu inside SetNewCmd /
// SetOnLaunchDone makes a re-cached Authenticator's second install a harmless
// no-op. The closure derives a FRESH bounded ctx PER invocation — never a
// captured stale ctx — and installs the platform kill plumbing
// (engineConfigureSubprocess configures the command completely before the fork
// starts it; see engine_subprocess_*.go).
//
// cooldownTTL is the gate lifetime a launch through THIS Authenticator
// arms — markLaunchCooldown's second argument. ⚠️ Unlike dur it is NOT a process
// constant, and the set-if-nil above applies to it: the FIRST install's value is
// CAPTURED by the SetNewCmd closure and serves every later launch on this cache
// entry. That is sound only because the TTL is a pure function of the launch's
// *clientcmdapi.ExecConfig (kubernetes.cooldownTTLForClass — class Silent gets
// CooldownTTL(), every other class gets 0) and that same config is part of the fork
// cache key (execfork cacheKey), so a stale capture can never disagree with the class
// of the entry it rides on: change the plugin, get a different Authenticator. Do NOT
// make this value depend on the ExecIntent, on cluster runtime state, or on anything
// else outside the cache key — the first intent to launch would then freeze its TTL
// onto every later launch of that cluster, silently and without a compile error.
//
// effConfigForLaunch builds the effective *clientcmdapi.ExecConfig for a fork
// NewAuthenticator launch, shared by WrapperFor and GetCredsEager (DRY). It does
// TWO things, ALWAYS on a COPY of cfg (never an in-place mutation — the fork
// cache-key includes the config + Env, and cfg is the shared
// restConfig.ExecProvider; mutating it would corrupt other callers / the cache,
// a lesson learned the hard way):
//
//  1. InteractiveMode normalisation — the fork rejects an empty/unset mode; the
//     probe path forces Never, the data path upgrades empty/Never to IfAvailable,
//     an explicit Always is preserved (identical on both call sites).
//  2. Append the DURABLE reaper marker (SCOUT_EXEC_REAPER_MARKER)
//     to Env. The marker MUST ride config.Env (→ a.env → the fork's unconditional
//     `cmd.Env = append(a.environ(), a.env...)` in execfork/exec.go) — NOT the
//     SetNewCmd closure's *exec.Cmd, whose c.Env the fork OVERWRITES. This is
//     the ONE marker seam that survives to the running
//     plugin so the OS-reaper can find it. Marking at BOTH NewAuthenticator sites
//     covers every launch path — eager, Refresh, and the lazy WrapperFor fork-RT.
func (e *Engine) effConfigForLaunch(cfg *clientcmdapi.ExecConfig, reqInteractive bool) *clientcmdapi.ExecConfig {
	desiredMode := clientcmdapi.NeverExecInteractiveMode
	if reqInteractive && cfg.InteractiveMode != clientcmdapi.AlwaysExecInteractiveMode {
		desiredMode = clientcmdapi.IfAvailableExecInteractiveMode
	} else if reqInteractive {
		desiredMode = clientcmdapi.AlwaysExecInteractiveMode
	}
	// Always COPY — both the InteractiveMode set and the marker append must never
	// touch the shared cfg (fork cache-key integrity).
	c := *cfg
	c.InteractiveMode = desiredMode
	// Fresh Env slice (do not alias cfg.Env) + the durable reaper marker.
	c.Env = append(append([]clientcmdapi.ExecEnvVar(nil), cfg.Env...),
		clientcmdapi.ExecEnvVar{Name: reaperMarkerKey, Value: e.reaperMarker})
	return &c
}

func (e *Engine) installLaunchPlumbing(a *execfork.Authenticator, contextName string, dur, cooldownTTL time.Duration, lowPriority bool) {
	engineCtx := e.engineCtx
	killGrace := e.killGrace
	// Per-Authenticator stash of the CURRENT in-flight launch's id. The
	// SetNewCmd closure (the newCmd factory, run inside refreshCredsLocked under
	// the fork a.mu) writes it; the onLaunchDone callback (the deferred completion
	// hook in the SAME refreshCredsLocked, also under a.mu) reads it. The fork
	// single-flights refreshCredsLocked under a.mu ⇒ exactly one launch in flight
	// per Authenticator, so this slot is unambiguous and a.mu already serialises
	// the write/read — do NOT add a mutex around it.
	var currentLaunchID uint64
	// The release func for THIS launch's slot, stashed exactly like
	// currentLaunchID above and safe for exactly the same reason — the fork
	// single-flights refreshCredsLocked under a.mu, and the deferred onLaunchDone runs
	// while that same a.mu is still held (it fires on the return of
	// refreshCredsLocked, before getCreds' deferred a.mu.Unlock). So launch N's slot is
	// always given back before launch N+1's closure can overwrite this field.
	//
	// ⚠️ That invariant rests on a.newCmd being reachable ONLY from refreshCredsLocked
	// under a.mu. A direct a.newCmd(...) call from anywhere else
	// breaks the acquire/release pairing — the fork's own tests already do this
	// (execfork/exec_test.go), so it is not a hypothetical.
	var currentRelease func()
	// Install the completion callback ONCE here, at the install site — NOT inside the
	// SetNewCmd closure. The closure is the newCmd factory, invoked by the fork from
	// inside refreshCredsLocked while a.mu is HELD; SetOnLaunchDone re-acquires a.mu,
	// and sync.Mutex is non-reentrant, so installing from within the closure would
	// self-deadlock. Here a.mu is NOT held (engine install, before any launch). The
	// callback closes over &currentLaunchID and reads it at FIRE time (in onLaunchDone,
	// under a.mu) — the closure writes currentLaunchID under a.mu per launch, so the
	// read always targets the launch that just returned. Set-if-nil ⇒ a re-cached
	// Authenticator's second install is a harmless no-op.
	a.SetOnLaunchDone(func() {
		// Give the slot back — but ONLY if this launch actually took one.
		// ⚠️ NEVER write an unconditional `<-e.launchSlots` here. This callback is
		// deferred right after a.newCmd returns and fires on
		// EVERY return of refreshCredsLocked, including the one where the slot was not
		// acquired; a receive from an empty channel would then block this goroutine
		// forever while it holds the fork's a.mu, killing the cluster outright — data
		// plane included, since RoundTrip takes a.mu on every request.
		if currentRelease != nil {
			currentRelease()
			currentRelease = nil
		}
		e.deregisterLaunch(contextName, currentLaunchID)
	})
	// Install the rejection re-mint rate limit (execfork patch P12). Set-if-zero
	// on the fork side, so the repeated calls this function makes across launches
	// are a no-op after the first. Zero interval = apparatus off.
	a.SetRemintInterval(e.remintInterval)
	e.installLaunchPriority(a, contextName, lowPriority)
	a.SetNewCmd(func(name string, args ...string) *exec.Cmd {
		// Fresh bounded ctx PER launch (one launch = one refreshCredsLocked).
		// The cancel cannot be deferred past the fork's cmd.Run() from inside
		// this factory, so it is reaped by chaining it into cmd.Cancel (fired
		// by exec.CommandContext when the ctx is done — i.e. on timeout-kill
		// or engine shutdown). On a normal completion the WithTimeout timer
		// simply expires at dur and is GC-reaped — a bounded ≤dur timer, NOT a
		// leak.
		ctx, cancel := context.WithTimeout(engineCtx, dur)
		// Take a launch slot. Placement is load-bearing in BOTH directions:
		//
		//   - AFTER the ctx above, because the wait has to be bounded by something and
		//     this ctx (engine ceiling, dur) is the only bound available in here;
		//   - BEFORE markLaunchCooldown below, because arming the cooldown starts the
		//     sign-in-expiry detect timer (armSignInDetectLocked,
		//     nonInteractiveTimeout). Arm it before the wait and a cluster that merely
		//     sat in the queue gets soft-held and painted NEEDS_AUTH without the plugin
		//     having run once. Do not "simplify" by hoisting this below.
		//
		// A failed acquire means the engine is going down (max-hold keeps slots
		// draining long before dur elapses). The factory has no error channel, so the
		// launch proceeds on an already-dead ctx: cmd.Start returns ctx.Err() without
		// firing c.Cancel, so no timeout-kill is recorded and the cluster surfaces the
		// plain error. Deliberately no cooldown for it either — nothing launched.
		release, waited, acquired := e.acquireLaunchSlot(ctx, contextName)
		currentRelease = release
		if !acquired {
			e.log.TypedWarnf(logger.LogTypeAuth,
				"execauth: launch slot not acquired, launch will fail fast (cluster=%s, waited_ms=%d)",
				contextName, waited.Milliseconds())
		}
		// Arm the per-cluster cooldown at the REAL launch moment (every
		// launch, not only reqInteractive ones — a background launch is the one
		// that opens the un-completable browser). A sibling poller's next getCreds
		// (re-queried under a.mu) then sees InCooldown==true
		// and bails ErrAcquireDisallowed → the live browser-tab count caps at 1.
		// Arming HERE (the closure already owns the launch) — not at client-build
		// in wrapExecAuthIfBypass — is what dodges the reused-client gap.
		// markLaunchCooldown takes killMu; this closure holds the fork's a.mu, and
		// killMu is never held while waiting on a.mu → no lock inversion (mirrors
		// the registerLaunch/signMu precedent below).
		e.markLaunchCooldown(contextName, cooldownTTL)
		// Register THIS launch's cancel
		// so a user reconnect (CancelAllForCluster) can SIGKILL it. This SetNewCmd
		// closure is the ONE UNIVERSAL launch chokepoint EVERY path traverses (eager
		// GetCredsEager, EagerCreds.Refresh 401 re-mint fired from the RoundTripper
		// OUTSIDE execResolveSF.Do, AND the lazy WrapperFor fork-RT
		// refreshCredsLocked->a.newCmd) so registering HERE catches all three paths
		// The registry is keyed by contextName (cluster), spanning
		// A_bg/A_data/A_probe. signMu is taken briefly here; this closure holds the
		// fork's a.mu and signMu is never held while waiting on a.mu so there is no
		// inversion. DEREGISTER via the fork's onLaunchDone completion callback
		// (installed above), which is engine-owned deregister plumbing:
		// onLaunchDone is the ONLY prompt,
		// leak-free completion seam for the lazy fork-RT path (the fork owns cmd.Run();
		// there is no Scout-side frame to defer in, and c.Cancel never fires on a clean
		// cmd.Run() success, so a ctx.Done/c.Cancel deregister would leak the entry to
		// dur=300s).
		//
		// The *exec.Cmd is built BEFORE registerLaunch on purpose — the
		// registry entry now carries it so the completion sites can report PID and
		// exit code. Moving these two lines up is behaviour-neutral: nothing between
		// them and registerLaunch depends on ordering (registerLaunch only needs the
		// cancel from the WithTimeout above), and the fork does not start the command
		// until this closure returns, so the window in which CancelAllForCluster can
		// see the launch is unchanged. Do NOT "restore" the old order.
		c := exec.CommandContext(ctx, name, args...)
		engineConfigureSubprocess(c, killGrace) // installs platform cmd.Cancel + WaitDelay
		if lowPriority {
			lowerPriorityAtCreation(c) // Windows creation flag; Unix lowers after start
		}
		launchID := e.registerLaunch(contextName, cancel, name, c)
		// Stash the CURRENT launch's id so the onLaunchDone callback (installed above)
		// deregisters the right one. Single-flight under a.mu ⇒ one in-flight launch
		// per Authenticator; this closure writes under a.mu and the callback reads
		// under a.mu (same refreshCredsLocked), so the stash is race-free.
		currentLaunchID = launchID
		// The launch-START marker. Its pair is logLaunchDone at whichever site
		// ends this launch. Debug — one line per plugin launch must not reach a
		// production INFO log.
		// waited_ms is how long this launch queued for a slot — the number that
		// says whether the configured width is right, without having to guess.
		e.log.TypedDebugf(logger.LogTypeAuth,
			"execauth: launch started (cluster=%s, id=%d, cmd=%s, waited_ms=%d)",
			contextName, launchID, name, waited.Milliseconds())
		platformCancel := c.Cancel
		c.Cancel = func() error {
			// Record WHY this launch's ctx fired so the health check can map a
			// timeout-kill → signInExpiredMessage (the SIGKILLed plugin returns
			// a plain *exec.ExitError, indistinguishable from a non-zero exit at
			// the error level — the in-Cancel ctx.Err() check is the ONLY
			// reliable signal). DeadlineExceeded = timeout-kill (mark);
			// Canceled = engine shutdown / CM teardown (do NOT mark).
			if ctx.Err() == context.DeadlineExceeded {
				e.markTimeoutKill(contextName)
			}
			cancel() // reap the per-launch timeout timer
			if platformCancel != nil {
				return platformCancel()
			}
			return nil
		}
		return c
	})
}

// EagerCreds is the result of the Scout-driven eager launch
// (GetCredsEager). It carries the resolved credential (token or cert, via the
// exported execfork.EagerCred carrier) plus the fork Authenticator handle the
// resolver needs for its dynamic token-injector + on-401 re-resolve. The exact
// field/method names are the contract the kubernetes resolver (exec_resolve.go)
// consumes — keep them stable. The resolver reads the token-mode credential via
// Refresh (which returns the live *execfork.EagerCred whose Token field the
// injector reads on EACH request), and the cert-mode credential via CertData;
// there is intentionally no standalone Token() getter (a static snapshot would
// stale a pooled client across rotation — the whole point of the dynamic injector).
type EagerCreds struct {
	cred        *execfork.EagerCred
	auth        *execfork.Authenticator
	contextName string
	// engine + cool let Refresh rebuild the per-acquire cooldown closures INTERNALLY
	// — the Scout-side 401-RT does not thread them. Storing the
	// whole CooldownOpts keeps a re-mint's closures byte-identical to the
	// initial acquire's, TTL and gate flag included.
	engine *Engine
	cool   CooldownOpts
}

// CertData returns the resolved cert-mode credential (PEM CertData/KeyData + the
// parsed *tls.Certificate) or nil for token mode. The resolver injects CertData/
// KeyData into rest.Config.TLSClientConfig and uses the parsed cert for the
// attach guard.
func (e *EagerCreds) CertData() *execfork.EagerCred {
	if e == nil || e.cred == nil || e.cred.Cert == nil {
		return nil
	}
	return e.cred
}

// Refresh re-runs the plugin NOW for an on-401 silent re-resolve (the Scout-side
// 401-RT in exec_resolve.go drives this for Silent-class plugins). It reuses the
// same fork single-flight + gate semantics as the initial eager acquire.
//
// The re-mint launch this drives — fired
// from the RoundTripper OUTSIDE execResolveSF.Do — STILL registers in liveLaunches
// and is killable by CancelAllForCluster. It does so via the UNIVERSAL SetNewCmd
// closure (e.auth.GetCredsEager → refreshCredsLocked → a.newCmd → installLaunchPlumbing's
// registerLaunch), the ONE chokepoint EVERY launch path traverses. The seam is the
// engine's launch closure, NOT the execResolveSF.Do site (which Refresh bypasses):
// anchoring at Do would miss this Refresh launch. No separate
// eager-seam register is added here — the single universal register +
// engine-owned onLaunchDone deregister are kept.
func (e *EagerCreds) Refresh(acquireAllowed bool) (*execfork.EagerCred, error) {
	if e == nil || e.auth == nil {
		return nil, errors.Join(ErrInvalidConfig, errors.New("execauth: nil eager authenticator"))
	}
	// Rebuild the cooldown closures internally from the stored engine +
	// cool (the Scout-side 401-RT no longer threads them). nil engine (defensive) →
	// no cooldown gating, matching the former nil-closure probe path.
	var cooldownActive func() bool
	var clearOnSuccess func()
	if e.engine != nil {
		cooldownActive, clearOnSuccess = e.engine.cooldownClosures(e.contextName, e.cool)
	}
	return e.auth.GetCredsEager(acquireAllowed, cooldownActive, clearOnSuccess)
}

// CredGeneration returns the credential generation of the underlying Authenticator
// — a counter that changes only when the cached token changes (execfork
// patch P12). The Scout 401 round-tripper snapshots it BEFORE a request and hands it
// back to MarkRejected, so a 401 about a token that has since been rotated cannot
// mark the fresh one as rejected.
//
// Zero on a nil / unconfigured EagerCreds — the same nil-safety Refresh has, and it
// is load-bearing: the round-tripper tests construct a bare &EagerCreds{}.
func (e *EagerCreds) CredGeneration() uint64 {
	if e == nil || e.auth == nil {
		return 0
	}
	return e.auth.CredGeneration()
}

// MarkRejected records that the API server refused the currently cached token, so
// the next eligible resolve re-runs the plugin instead of serving it (execfork
// patch P12). Returns true only when this call STARTED a rejection episode,
// which is the edge the caller logs.
//
// gen is the generation observed before the request that came back 401; a mismatch
// means the credentials were already rotated and nothing is marked. Nil-safe for the
// same reason as CredGeneration.
func (e *EagerCreds) MarkRejected(gen uint64) bool {
	if e == nil || e.auth == nil {
		return false
	}
	return e.auth.MarkRejected(gen)
}

// CooldownOpts carries the per-launch cooldown knobs for GetCredsEager. A struct
// rather than three more positional parameters: the call already takes ctx plus five
// arguments, and this package's own EngineOption doc records the project's position
// against growing positional signatures.
type CooldownOpts struct {
	// RespectCooldown means "this caller participates in the cooldown apparatus at
	// all". It drives clearOnSuccess (a successful launch ENDS the episode) and, by
	// its NEGATION, the priority bypass at the launch cap. Keep it TRUE unless a
	// human is waiting on the result.
	RespectCooldown bool

	// GateCooldown means "an armed cooldown may REFUSE this launch". Split out from
	// RespectCooldown: the forced validation pass has to break OUT of the
	// gate, but must NOT disarm the concurrency cap while doing it for up to 58
	// clusters at once. Expressing the forced pass as RespectCooldown=false would do
	// both, which is the trap to avoid. Ignored when RespectCooldown is
	// false (there is no gate to open).
	GateCooldown bool

	// TTL is how long a cooldown armed by THIS launch stays shut. Zero (the default)
	// is the FOREVER sentinel — shut until an explicit ClearCooldown, i.e. the
	// original behaviour. Only a Silent-class launch gets a finite value, and the
	// class decision is made in package kubernetes (gateForIntent): execauth stays
	// class-AGNOSTIC because ClassifyExecPlugin lives one layer up and importing it
	// here would be an import cycle.
	TTL time.Duration

	// SilentClass marks a plugin that never prompts (the Silent class, decided in
	// package kubernetes for the same import-cycle reason as TTL). Only such a
	// launch may run at lowered priority (engine_launch_priority.go).
	SilentClass bool
}

// GetCredsEager is the EAGER sibling of WrapperFor:
// it runs the plugin NOW under the Scout-driven launch moment and returns the
// resolved credential, instead of handing back the lazy InstallOnRestConfig
// closure. It shares ALL of WrapperFor's launch plumbing (installLaunchPlumbing:
// SetNewCmd / markLaunchCooldown / registerLaunch / SetOnLaunchDone, the uniform
// e.interactiveTimeout kill deadline, the IDENTICAL InteractiveMode normalisation
// so the fork cache-key is consistent) but drives getCreds on the Authenticator
// NOW. Scout owns the launch moment; it does NOT call InstallOnRestConfig (TLS
// stays intact, ExecProvider is disarmed by the resolver, not here).
//
// reqInteractive selects InteractiveMode (the cache key) exactly as WrapperFor.
// acquireAllowed gates the plugin run on an expired-cred refresh (P7).
// cool drives the engine-built cooldown closures
// internally (cooldownClosures) — no Scout-threaded closures, no
// execfork→execauth import cycle.
func (e *Engine) GetCredsEager(
	ctx context.Context,
	reqInteractive, acquireAllowed bool,
	contextName string,
	cfg *clientcmdapi.ExecConfig,
	cluster *clientauthv1.Cluster,
	cool CooldownOpts,
) (*EagerCreds, error) {
	// Closures built internally from cool.
	cooldownActive, clearOnSuccess := e.cooldownClosures(contextName, cool)
	if cfg == nil {
		return nil, errors.Join(ErrInvalidConfig, errors.New("execauth: nil ExecConfig"))
	}
	internalCluster, err := toInternalCluster(cluster)
	if err != nil {
		return nil, errors.Join(ErrInvalidConfig, err)
	}

	// InteractiveMode normalisation — IDENTICAL to WrapperFor. COPY the struct
	// (the fork cache-key includes InteractiveMode; in-place mutation would
	// corrupt the shared restConfig.ExecProvider / other callers).
	effCfg := e.effConfigForLaunch(cfg, reqInteractive)

	a, err := execfork.NewAuthenticator(e.cache, effCfg, internalCluster)
	if err != nil {
		// Config error (unknown apiVersion) → InvalidArgument synchronous.
		return nil, errors.Join(ErrInvalidConfig, err)
	}

	// SAME shared launch plumbing as WrapperFor (kill/cooldown/orphan-safety).
	// Runs BEFORE GetCredsEager below, so the P12 re-mint interval is installed
	// before the first getCreds consults it.
	e.installLaunchPlumbing(a, contextName, e.interactiveTimeout, cool.TTL, e.lowPriorityFor(reqInteractive, cool.SilentClass))

	// Run the plugin NOW under the fork a.mu single-flight (getCreds serializes
	// cached-check + refreshCredsLocked). acquireAllowed + cooldownActive ride the
	// per-acquire gate. This is the Scout-driven launch. ctx is reserved for future
	// cancellation symmetry with WrapperFor (the per-launch bounded ctx is owned by
	// the SetNewCmd closure; getCreds itself takes no ctx).
	//
	// This launch registers in liveLaunches
	// via the UNIVERSAL SetNewCmd closure installed just above (a.GetCredsEager →
	// refreshCredsLocked → a.newCmd → registerLaunch) — the ONE chokepoint BOTH this
	// initial eager resolve AND EagerCreds.Refresh traverse. So it is killable by
	// CancelAllForCluster without a separate eager-seam register: the single
	// universal register + engine-owned onLaunchDone deregister are kept. The
	// seam is the engine launch closure, NOT the execResolveSF.Do site (which Refresh
	// bypasses → anchoring there would miss the Refresh launch).
	_ = ctx
	// A background sweep resolve is exactly (reqInteractive=false,
	// RespectCooldown=true) — see gateForIntent in the resolver. Anything else is
	// driven by a person waiting on the result (explicit reconnect, probe, forced
	// re-validation), so it bypasses the launch limit rather than queueing behind the
	// sweep. Silent plugins make this necessary: their probe resolves with
	// interactive=false and therefore shares the background Authenticator.
	//
	// ⚠️ Increment and defer stay on ONE line: split them across branches and a cluster
	// keeps priority forever, silently losing its limit.
	if reqInteractive || !cool.RespectCooldown {
		defer e.beginPriorityAcquire(contextName)()
	}
	cred, err := a.GetCredsEager(acquireAllowed, cooldownActive, clearOnSuccess)
	if err != nil {
		// Runtime auth-fail surfaces here; the resolver maps it via MapAuthFailure.
		return nil, err
	}
	return &EagerCreds{cred: cred, auth: a, contextName: contextName, engine: e, cool: cool}, nil
}

// markTimeoutKill records a timeout-kill for one cluster (called from the
// SetNewCmd c.Cancel hook when the per-launch ctx is context.DeadlineExceeded).
// Sets ONLY the one-shot timeoutKills marker (consumed by LastKillWasTimeout on
// the validator/relist path). It does NOT arm the cooldown — the kill now
// fires at the uniform 300s ceiling (too late to cap a per-tick storm), so the
// cooldown is armed on-LAUNCH via markLaunchCooldown and cleared on silent-success
// / ProbeCluster (ClearCooldown). The two markers are now fully decoupled.
func (e *Engine) markTimeoutKill(contextName string) {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	e.timeoutKills[contextName] = true
	// The cooldown is NOT armed here. The kill fires at the uniform
	// 300s ceiling (too late to cap a per-tick storm), so the cooldown is armed
	// on-LAUNCH via markLaunchCooldown (engine.go SetNewCmd closure) instead.
	// markTimeoutKill keeps only the one-shot timeoutKills marker (UX / detect
	// signal consumed by LastKillWasTimeout on the validator/relist path).
	e.log.TypedError(logger.LogTypeAuth, "execauth: exec plugin timeout-killed by engine deadline (cluster="+contextName+")")
}

// SetOnSignInExpired wires the Scout-layer early sign-in-expiry callback (the
// soft-hold seam). Set once, right after NewEngine, BEFORE any launch. nil leaves the
// detector disabled. Guarded by killMu (read in markLaunchCooldown / the timer).
func (e *Engine) SetOnSignInExpired(cb func(contextName string)) {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	e.onSignInExpired = cb
}

// SetOnSilentSuccess wires the Scout-layer silent-success RECOVERY callback.
// Set once, right after NewEngine, BEFORE any launch. nil leaves the
// recovery disabled. Guarded by killMu (sibling of onSignInExpired). The callback
// is fired from the fork's clearOnSuccess seam (see cooldownClosures) on a
// background silent re-mint — the engine dispatches it so Scout (CM) un-pauses the
// cluster via OnSuccess/ResumeOnSilentSuccess.
//
// It fires on EVERY successful background re-mint, held or not, so it is NOT a health
// verdict: a plugin exiting 0 proves it printed a token, never that the API server
// accepts it. The CM therefore RESTORES the visible status (resume + green)
// only when an auth-hold was in effect — see ResumeOnSilentSuccess.
func (e *Engine) SetOnSilentSuccess(cb func(contextName string)) {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	e.onSilentSuccess = cb
}

// cooldownClosures builds the two per-acquire cooldown seams the fork consumes:
// cooldownActive, which the fork asks before running the plugin,
// and clearOnSuccess, which it calls after a successful silent refresh. It replaces
// the former Scout-layer transitionalGate (cluster_client.go), which threaded the
// closures through the WrapperFor/GetCredsEager/Refresh signatures. clearOnSuccess
// clears the cooldown AND fires onSilentSuccess on a GOROUTINE: it runs under the
// fork a.mu, and the Scout recovery (informer-pool work) would re-introduce the 300s
// block if run inline. Idempotent + nil-safe on the Scout side. Closures (not
// *Engine) keep execfork decoupled from execauth (no cycle).
//
// THE TWO ARE NOT ONE FLAG. clearOnSuccess is built whenever the
// caller participates in the apparatus at all, because a successful launch must be
// able to END the episode on EVERY route, including the forced pass. cooldownActive —
// the closure that actually refuses a launch — is built only when the caller ALSO
// asks for the gate. That is what lets the forced pass keep RespectCooldown=true, so
// GetCredsEager's `!cool.RespectCooldown` priority bypass is never armed for a
// 58-cluster pass and the launch cap survives, while the pass is still not
// refused by the very gate it exists to break out of.
//
// A nil cooldownActive is the fork's "no gate" contract, not an error.
func (e *Engine) cooldownClosures(contextName string, cool CooldownOpts) (cooldownActive func() bool, clearOnSuccess func()) {
	if !cool.RespectCooldown {
		return nil, nil
	}
	if cool.GateCooldown {
		cooldownActive = func() bool { return e.InCooldown(contextName) }
	}
	clearOnSuccess = func() {
		e.ClearCooldown(contextName)
		e.killMu.Lock()
		cb := e.onSilentSuccess
		e.killMu.Unlock()
		if cb != nil {
			go cb(contextName)
		}
	}
	return cooldownActive, clearOnSuccess
}

// LastKillWasTimeout reports AND consumes the per-cluster timeout-kill marker
// (one-shot: a successful next validate must not see a stale flag). nil-safe is
// the CALLER's job (cm.execAuthEngine may be nil in embedded mode / non-exec
// CMs).
func (e *Engine) LastKillWasTimeout(contextName string) bool {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	v := e.timeoutKills[contextName]
	delete(e.timeoutKills, contextName)
	return v
}

// ArmTimeoutKillForTest sets the one-shot timeout-kill marker for contextName
// WITHOUT a real launch/deadline-kill, so cross-package tests (the kubernetes
// ClusterManager.MapAuthFailure clause (c) + the connectivity
// short-circuit / drain, cluster_client.go) can exercise the consume-on-read
// marker against a REAL *Engine instead of an always-true stub — preserving the
// genuine LastKillWasTimeout delete-on-read semantics the drain depends on.
// TEST-ONLY sibling of ArmCooldownForTest — production arms via markTimeoutKill
// from the SetNewCmd c.Cancel deadline hook; this does NOT touch that path.
func (e *Engine) ArmTimeoutKillForTest(contextName string) {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	e.timeoutKills[contextName] = true
}

// liveLaunch is one in-flight plugin launch: its cancel (the kill handle)
// plus the trace metadata the completion sites report. cmd is the very
// *exec.Cmd the SetNewCmd closure handed to the fork, so PID and exit code can be
// read once cmd.Run() has returned — both are nil on the error paths that return
// before the process is started, so every read MUST be nil-guarded.
type liveLaunch struct {
	cancel  context.CancelFunc
	cmd     *exec.Cmd
	started time.Time
	name    string // plugin command, for the log line
}

// pid returns the OS pid of the launched plugin, or 0 when the process was never
// started (error before cmd.Run) — the value only exists to correlate a log line
// with what the OS process table showed.
func (l *liveLaunch) pid() int {
	if l == nil || l.cmd == nil || l.cmd.Process == nil {
		return 0
	}
	return l.cmd.Process.Pid
}

// exitCode returns the plugin's exit status, or -1 when it is not known yet
// (process never started, or still running at a kill site). -1 is also what Go
// reports for a signal-terminated process, which is the honest answer here.
func (l *liveLaunch) exitCode() int {
	if l == nil || l.cmd == nil || l.cmd.ProcessState == nil {
		return -1
	}
	return l.cmd.ProcessState.ExitCode()
}

// registerLaunch stores an in-flight plugin launch under (contextName, launchID)
// so CancelAllForCluster can SIGKILL it on an explicit user reconnect.
// EVERY launch registers (no class predicate). Called from the SetNewCmd closure
// (which runs holding the fork's a.mu) — signMu is taken briefly and never held
// while waiting on a.mu, so no lock inversion. Returns the launchID the caller
// stashes for the fork's onLaunchDone completion callback to hand back to
// deregisterLaunch (NOT a ctx.Done watcher — see deregisterLaunch).
func (e *Engine) registerLaunch(contextName string, cancel context.CancelFunc, name string, cmd *exec.Cmd) uint64 {
	e.signMu.Lock()
	defer e.signMu.Unlock()
	e.nextLaunchID++
	id := e.nextLaunchID
	m := e.liveLaunches[contextName]
	if m == nil {
		m = map[uint64]*liveLaunch{}
		e.liveLaunches[contextName] = m
	}
	m[id] = &liveLaunch{cancel: cancel, cmd: cmd, started: time.Now(), name: name}
	return id
}

// deregisterLaunch removes one launch from the registry on its completion (fired
// by the fork's onLaunchDone callback, on EVERY refreshCredsLocked return path:
// success and all error returns, promptly — not at the dur deadline). Idempotent
// by launchID. Prunes the inner map when empty so repeated reconnects do not grow
// liveLaunches (leak guard).
//
// This is the NORMAL completion seam and it logs the launch's lifetime. It
// is NOT the only one — CancelAllForCluster and ForgetCluster drop entries
// themselves, so a launch killed by a reconnect never reaches here (the later
// onLaunchDone finds nothing and is a no-op). Those two sites log their own
// completion; see the note on each.
func (e *Engine) deregisterLaunch(contextName string, launchID uint64) {
	e.signMu.Lock()
	var entry *liveLaunch
	if m := e.liveLaunches[contextName]; m != nil {
		entry = m[launchID]
		delete(m, launchID)
		if len(m) == 0 {
			delete(e.liveLaunches, contextName)
		}
	}
	e.signMu.Unlock()

	// Log OUTSIDE signMu — same collect-under-lock / act-outside-lock discipline
	// CancelAllForCluster uses for cancel(). entry is nil on an idempotent repeat.
	if entry != nil {
		e.logLaunchDone(contextName, launchID, entry, "completed")
	}
}

// logLaunchDone emits the lifetime record for a launch that has RUN TO
// COMPLETION. Only safe from the fork's onLaunchDone path: that callback fires on
// the same goroutine that just returned from cmd.Run(), so the process is reaped
// and Process/ProcessState are stable. Debug — at 110 clusters a production INFO
// log must not carry a line per plugin launch. MUST be called with signMu released.
func (e *Engine) logLaunchDone(contextName string, launchID uint64, l *liveLaunch, outcome string) {
	e.log.TypedDebugf(logger.LogTypeAuth,
		"execauth: launch %s (cluster=%s, id=%d, cmd=%s, duration_ms=%d, pid=%d, exit=%d)",
		outcome, contextName, launchID, l.name, time.Since(l.started).Milliseconds(), l.pid(), l.exitCode())
}

// logLaunchKilled emits the lifetime record for a launch killed while STILL
// RUNNING (reconnect supersede, cluster forget).
//
// ⚠️ It deliberately reports NO pid and NO exit code. At a kill site the plugin
// is by definition still alive, so the fork goroutine is concurrently inside
// cmd.Run() writing cmd.Process — *exec.Cmd is not safe for concurrent access,
// and reading it here is a real data race (caught by -race on
// TestRegistryConsistency_AfterOutOfBandKill). Duration and the plugin command
// are what these sites can honestly report; the PID belongs to the completion
// path. Do NOT "unify" this with logLaunchDone.
func (e *Engine) logLaunchKilled(contextName string, launchID uint64, l *liveLaunch, outcome string) {
	e.log.TypedDebugf(logger.LogTypeAuth,
		"execauth: launch %s while running (cluster=%s, id=%d, cmd=%s, duration_ms=%d)",
		outcome, contextName, launchID, l.name, time.Since(l.started).Milliseconds())
}

// CancelAllForCluster SIGKILLs EVERY in-flight plugin launch for one cluster, so
// an explicit user reconnect supersedes the stale launches — crucially the
// background blocker (A_bg, reqInteractive=false) that holds the fork a.mu and
// would otherwise survive to the 300s deadline blocking the whole data-plane.
// It collects every cancel under signMu, clears the inner map, releases
// signMu, then calls each cancel() OUTSIDE the lock (each → SIGKILL -pgid via the
// per-launch ctx → c.Cancel → cmd.Run() returns → a.mu frees within KillGrace).
// cancel() OUTSIDE signMu mirrors the prior single-slot supersede precedent to
// avoid inversion with the fork a.mu. The supersede-kill is context.Canceled (NOT
// DeadlineExceeded), so the c.Cancel hook does NOT mark a timeout-kill and the
// kill would otherwise be invisible — this Info-level marker makes it observable
// and testable. Info, not Error: a user-initiated supersede is not an error.
func (e *Engine) CancelAllForCluster(contextName string) {
	e.signMu.Lock()
	killed := make(map[uint64]*liveLaunch, len(e.liveLaunches[contextName]))
	for id, l := range e.liveLaunches[contextName] {
		killed[id] = l
	}
	delete(e.liveLaunches, contextName)
	e.signMu.Unlock()

	for _, l := range killed {
		l.cancel()
	}
	if len(killed) > 0 {
		e.log.TypedInfo(logger.LogTypeAuth,
			"execauth: preemptively killed "+strconv.Itoa(len(killed))+
				" in-flight launch(es) on reconnect (cluster="+contextName+")")
		// This site drops the entries itself, so the fork's later
		// onLaunchDone → deregisterLaunch finds nothing and stays silent. Without
		// these lines the lifetime of a preemptively killed launch — the very case
		// the preemptive kill exists for — would be the one that never gets measured.
		for id, l := range killed {
			e.logLaunchKilled(contextName, id, l, "killed-on-reconnect")
		}
	}
}

// ForgetCluster drops the per-cluster timeout-kill / cooldown / live-launch
// state when a cluster is removed — bounded-growth hygiene + multi-tenancy
// readiness. nil-safe map ops. It CANCELS any live launches for the removed
// cluster BEFORE dropping the key (previously the handle was dropped without a kill
// → orphaned process), using the collect-under-signMu / invoke-outside-signMu
// discipline of CancelAllForCluster.
func (e *Engine) ForgetCluster(contextName string) {
	e.killMu.Lock()
	delete(e.timeoutKills, contextName)
	delete(e.cooldowns, contextName)
	delete(e.cooldownGens, contextName)
	e.stopSignInTimerLocked(contextName)
	e.killMu.Unlock()

	// Same bounded-growth contract as the three maps above — a removed cluster
	// must not leave a priority counter behind.
	e.forgetPriorityAcquires(contextName)

	// Cancel any live launches for the removed cluster BEFORE dropping the
	// key (previously the handle was dropped without a kill → orphaned process).
	// Collect under signMu, invoke OUTSIDE (same as CancelAllForCluster).
	e.signMu.Lock()
	killed := make(map[uint64]*liveLaunch, len(e.liveLaunches[contextName]))
	for id, l := range e.liveLaunches[contextName] {
		killed[id] = l
	}
	delete(e.liveLaunches, contextName)
	e.signMu.Unlock()
	for _, l := range killed {
		l.cancel()
	}
	// Same reason as in CancelAllForCluster — the entries are dropped here,
	// so onLaunchDone will not report these launches. Same no-pid caveat too.
	for id, l := range killed {
		e.logLaunchKilled(contextName, id, l, "killed-on-cluster-forget")
	}
}

// Shutdown cancels the engine kill-context → SIGKILLs every in-flight
// exec-plugin process group across all clusters on this CM (per-CM kill).
// Idempotent + safe to call multiple times (context.CancelFunc is). No new
// goroutine (the fork's cmd.Run() is synchronous). Called from
// ClusterManager.Stop(). engineCancel() already SIGKILLs every
// in-flight group (every per-launch ctx derives from engineCtx), so Shutdown just
// clears the liveLaunches map for hygiene — NO separate per-entry kill (it would be
// redundant with engineCancel).
func (e *Engine) Shutdown() {
	e.killMu.Lock()
	for _, t := range e.signInTimers {
		if t != nil {
			t.Stop()
		}
	}
	e.killMu.Unlock()
	e.signMu.Lock()
	e.liveLaunches = map[string]map[uint64]*liveLaunch{}
	e.signMu.Unlock()
	e.engineCancel()
}

// NewReaper builds the abandoned-plugin OS-reaper bound to THIS engine's durable
// marker. The marker is single-sourced on the engine (reaperMarker),
// so the reaper's enumeration scanner matches exactly the launches
// effConfigForLaunch tagged. The caller (NewClusterManager) Start()s it and wires
// its Stop() into ClusterManager.Stop (no goroutine leak).
func (e *Engine) NewReaper() *ExecReaper {
	return newExecReaper(e.reaperMarker, e.log)
}

// toInternalCluster converts the Scout-carried v1 cluster to the fork's
// internal hub type (the type NewAuthenticator expects). nil → nil.
func toInternalCluster(in *clientauthv1.Cluster) (*clientauthentication.Cluster, error) {
	if in == nil {
		return nil, nil
	}
	out := &clientauthentication.Cluster{}
	if err := clientauthv1.Convert_v1_Cluster_To_clientauthentication_Cluster(in, out, nil); err != nil {
		return nil, err
	}
	return out, nil
}

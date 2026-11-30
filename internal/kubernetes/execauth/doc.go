// Package execauth drives the vendored client-go exec authenticator
// (internal/kubernetes/execfork) for Scout's cluster clients with hard
// subprocess cancellation and cross-platform process-group / Job-Object
// lifecycle.
//
// Eager model: the per-CM Engine drives
// the fork via GetCredsEager — it runs the plugin NOW (under the ctx-killable launch
// plumbing: SetNewCmd + the uniform 300s kill + onLaunchDone deregister) and returns
// an EagerCreds carrier. The Scout resolver (internal/kubernetes/exec_resolve.go) then
// injects the credential into NATIVE *rest.Config fields — token via a dynamic injector
// chained with a Scout-side class-aware 401-RT, cert via static CertData/KeyData. The
// LAZY fork-baked transport path (the per-client roundTripper that set the Bearer
// header + did a native next-request 401-refresh + cert-mode GetCertHolder, installed
// onto a *rest.Config) was DELETED — there is no baked transport anymore,
// which is what closed the TLS-break class (cleared TLS on the upgrade transport).
// The reactive 401 refresh is now the Scout-side class-aware 401-RT. The Scout LRU credential
// cache + from-scratch Run() runner were already retired earlier (the fork's per-CM
// cache provides singleflight + expiry).
//
// Public surface:
//   - NewEngine(parent, interactiveTimeout, nonInteractiveTimeout, killGrace, log,
//     opts ...EngineOption) *Engine — the per-CM vendored-fork credential
//     authenticator. Options: WithMaxConcurrentLaunches /
//     WithLaunchSlotMaxHold bound concurrent plugin launches (omit both
//     for the unlimited behaviour); WithRemintInterval rate-limits
//     re-mints of API-REJECTED credentials (execfork P12; omit for the
//     behaviour where a rejected token was served until nominal expiry).
//   - (*Engine).GetCredsEager(ctx, reqInteractive, acquireAllowed, contextName,
//     *clientcmdapi.ExecConfig, *v1.Cluster, CooldownOpts) (*EagerCreds, error) —
//     resolves the credential NOW under the killable launch plumbing and returns it for
//     native injection (no baked transport). acquireAllowed (P7) + the engine-built
//     cooldown overlay (P7 ext, from CooldownOpts) + the clear-on-silent-success
//     hook (P9) gate background browser sign-in inside the shared getCreds gate.
//     Every launch arms the per-cluster cooldown on-LAUNCH (markLaunchCooldown) and
//     uses the uniform InteractiveTimeout (300s) kill for ALL launches. Config errors
//     surface synchronously as ErrInvalidConfig.
//   - (*EagerCreds).Refresh(acquireAllowed) — on-401 silent re-resolve (driven by the
//     Scout-side class-aware 401-RT for Silent plugins); re-runs the plugin through the
//     SAME killable launch plumbing + getCreds gate.
//   - (*EagerCreds).CredGeneration() / MarkRejected(gen) — the rejection seam.
//     The 401-RT snapshots the generation before a request and, on a 401, marks the
//     token the server refused so the next eligible resolve re-runs the plugin instead
//     of serving it from cache. The generation makes that marking race-safe: the RT
//     cannot know which token was sent, because the injector sets the header below it.
//   - (*Engine).SetOnSignInExpired(cb func(contextName)) — wire the Scout soft-hold
//     callback for the EARLY sign-in-expiry detect (set once, before any launch).
//     The engine arms a per-cluster timer on-LAUNCH; if the cooldown is still armed
//     after NonInteractiveTimeout (the detect budget, default 5s), cb fires so Scout
//     reds + suspends ~budget after expiry instead of at the 300s kill ceiling.
//   - (*Engine).Shutdown() — SIGKILL in-flight plugins (per-CM kill).
//   - (*Engine).LastKillWasTimeout(contextName) bool — per-cluster timeout-kill
//     marker (consume-on-read), consulted by ValidateClusterHealth.
//   - Sentinel errors: ErrInvalidConfig (live), ErrCancelled, ErrPluginExit,
//     ErrDecode (callers branch via errors.Is — see runner.go for the contract).
//
// Out of scope:
//   - device-code / stdin plugins
//   - Plugin-binary allowlist policy
//   - Prometheus metrics (precedent: internal/kubernetes/informer/pool_metrics.go)
package execauth

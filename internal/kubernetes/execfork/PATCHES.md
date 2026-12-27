# execfork — vendored client-go exec authenticator + Scout patches

This package is a **vendored fork** of the client-go built-in exec credential
authenticator. It is not first-party code — `exec.go` and `metrics.go` are
copied from upstream and carry the upstream Apache-2.0 copyright header. This
file is the single source of truth for **what was changed** and **how to
re-vendor** when client-go is upgraded.

## Source

| Field | Value |
|---|---|
| Module | `k8s.io/client-go` |
| Version | **v0.37.1** |
| Upstream path | `plugin/pkg/client/auth/exec/{exec.go,metrics.go}` |
| Vendored path | `internal/kubernetes/execfork/{exec.go,metrics.go}` |

### Re-vendor history

- **v0.34.1 → v0.37.1**. Upstream added the credential plugin policy
  (`api.ExecConfig.PluginPolicy`: `ValidatePluginPolicy` in `newAuthenticator`, the
  command normalized with `filepath.Clean`, the allowlist check
  `updateCommandAndCheckAllowlistLocked` right before `cmd.Run()`, and
  `incrementPolicyMetric` in `metrics.go`), `metrics.EnsureRegistered()` in
  `GetAuthenticator`, and moved `dump` from apimachinery to `k8s.io/utils/dump`.
  All taken verbatim; `EnsureRegistered` is called from `NewAuthenticator`, the P2
  replacement of `GetAuthenticator`. No Scout patch had to change. Scout sets no
  `PluginPolicy` (it is programmatic, never read from a kubeconfig), so every
  plugin stays allowed. `klog` is imported again (the allowlist resolution logs).

All referenced APIs are external client-go / apimachinery packages already in
`go.mod`, so the only structural edit on import is the package rename — no
import-path rewrites.

## Scout patches (the ONLY divergences from upstream)

Each patch is intentional and must be re-applied after a re-vendor. Patches are
listed in the order they were applied.

### P1 — package rename

```diff
-package exec
+package execfork
```
Both files. A provenance block (`// Origin: ...`) is also prepended under the
Apache header in each file — keep it.

### P2 — remove process-global cache; export caller-owned cache

The upstream `globalCache` is a process-wide singleton — incompatible with
Scout's per-ClusterManager multi-tenancy boundary. Removed entirely; the cache
type is exported so `execauth.Engine` (a different package) can hold one per CM
and pass it back into `NewAuthenticator`.

- **Delete** `var globalCache = newCache()` (`exec.go` var block).
- **Delete** `GetAuthenticator(config, cluster)` — it was the sole consumer of
  `globalCache`. Replace with an exported `NewAuthenticator(c *Cache, config,
  cluster)` that takes a caller-owned cache.
- **Export the cache type**: `type cache` → `type Cache`,
  `func newCache() *cache` → `func NewCache() *Cache`; update receiver/param
  types on `get`/`put`/`newAuthenticator`/`NewAuthenticator` (`*cache` →
  `*Cache`). `cacheKey` unaffected. `newAuthenticator` stays unexported.

`golang.org/x/term` import stays (still used by `NewAuthenticator` →
`newAuthenticator` via `term.IsTerminal`).

### P3 — remove cert-expiry tracker process-global

Scout exports no client-cert-expiry Prometheus gauge, and the upstream
`certificateExpirationTracker.m map[*Authenticator]time.Time` is a
**never-evicted** per-Authenticator map → unbounded growth on every refresh
(memory-leak vector). Deleted entirely.

- **Delete** in `metrics.go`: `type certificateExpirationTracker`,
  `var expirationMetrics`, and the `(*certificateExpirationTracker).set` method.
- **Delete** in `exec.go` (end of `refreshCredsLocked`): the `expiry` local +
  the `expirationMetrics.set(a, expiry)` call (the cert-expiry block). Without
  this `exec.go` would not compile (orphaned reference).
- `metrics.go` imports: **drop** `sync` and `time` (used only by the tracker);
  **keep** `reflect` (still used by `incrementCallsMetric` via `reflect.TypeOf`),
  plus `errors`/`io/fs`/`os/exec`/`klog`/`metrics`.
- **Keep verbatim** (stateless package-level increments — multi-tenancy-safe):
  `incrementCallsMetric` (`metrics.go`), `metrics.ExecPluginCalls`,
  `metrics.ClientCertRotationAge` (`exec.go`). Deliberately unpatched.

### P4 — ctx-killable command factory + setter

The single behavioural patch. Upstream launches the plugin via
`cmd := exec.Command(a.cmd, a.args...)` (`refreshCredsLocked`, upstream
`exec.go:436`). Patch replaces **only** that one construction line — the
`cmd.Env` / `cmd.Stderr` / `cmd.Stdout` / conditional `cmd.Stdin` assignments
and `cmd.Run()` are UNCHANGED.

- **Add** an unexported field `newCmd func(name string, args ...string)
  *exec.Cmd` to the `Authenticator` struct.
- **Add** an exported, mutex-guarded `SetNewCmd(fn)` setter: set-if-nil **under
  `a.mu`**. The fork publishes `a` to its cache (`c.put`) BEFORE
  `NewAuthenticator` returns, so a concurrent `getCreds`→`refreshCredsLocked`
  can read `a.newCmd` under `a.mu` while the engine sets it — an unlocked write
  would be a `-race` data race. Set-if-nil keeps it idempotent (first fn wins).
- **Patch the launch site** to a nil-guarded factory call:
  ```go
  var cmd *exec.Cmd
  if a.newCmd != nil {
      cmd = a.newCmd(a.cmd, a.args...)
  } else {
      cmd = exec.Command(a.cmd, a.args...)
  }
  ```
  The nil-guard preserves upstream parity for any path that builds an
  Authenticator without an engine. The factory closure (installed by
  `execauth.Engine`) derives a FRESH bounded ctx per invocation and installs
  `exec.CommandContext` + the platform kill plumbing — it must NOT bake a
  per-refresh ctx into the cached Authenticator.
- **GUARD — `cmd.Env` is fork-owned.** The launch
  site rebuilds `cmd.Env = append(a.environ(), a.env...)` AFTER the
  `newCmd`/`SetNewCmd` factory runs. Anything the `SetNewCmd`
  closure writes to `c.Env` is therefore OVERWRITTEN and never reaches the plugin
  process. To inject per-launch env that MUST survive to the child (e.g. the
  reaper launch-time marker), set it on the `config.Env` passed to
  `NewAuthenticator` — it flows into `a.env` and is re-appended at the rebuild, so
  it survives. NEVER inject per-launch env in the `SetNewCmd` closure.

### P5 — RETIRED (was: exported Token() accessor)

P5 was the 2A token accessor (the exported `Token` method on `*Authenticator`).
The later re-cut DELETED it: auth is now driven through the fork's
NATIVE `roundTripper` (token-wrap + `maybeRefreshCreds` next-request 401-refresh)
installed via **P6** (`InstallOnRestConfig`), so the accessor had no consumer. The
re-vendor procedure no longer re-applies P5; this slot is retained only so the
patch numbering (P6) stays stable across history.

### P6 — RETIRED (was: transport-config seam `InstallOnRestConfig` + `UpdateTransportConfig` token-wrap)

P6 was the lazy seam: `InstallOnRestConfig` ran `rc.TransportConfig()` →
`UpdateTransportConfig` (token-wrap 401-refresh via `maybeRefreshCreds` +
`GetCertHolder` cert-mode + connrotation dial) → `transport.New`, baking the fork's
NATIVE `roundTripper` onto `rc.Transport`. **The de-fork DELETED it**: auth is
now EAGER — `GetCredsEager` (P11) resolves the credential NOW and the Scout resolver
injects it into native `rest.Config` fields (token via a dynamic injector +
Scout-side class-aware 401-RT, cert via static `CertData`/`KeyData`). The fork-baked
roundTripper + `UpdateTransportConfig` + the connrotation/`getCert` cert-rotation dial
are GONE. The re-vendor procedure no longer re-applies P6; this slot is retained only
so the patch numbering stays stable across history (like P5/P8). See P11 for the
surviving eager path.

### P7 — RETIRED RT-SIDE (was: per-client `acquireAllowed`/cooldown roundTripper fields)

P7 added the no-acquire gate to `getCreds`: when cached creds are expired AND the
caller is on a no-acquire path (`acquireAllowed=false`), `getCreds` returns the
fork-local `ErrAcquireDisallowed` WITHOUT running the plugin — refusing the browser
sign-in at the credential layer (the only reliable guarantee against a browser-OAuth
plugin that ignores `InteractiveMode=Never`). The cooldown extension (P7-ext) added a DYNAMIC
`cooldownActive func() bool` overlay, re-queried inside `getCreds` under `a.mu`, that
refuses a reused client once the cluster enters the post-timeout-kill cooldown
(build-once-reuse storm cap).

**The GATE LOGIC SURVIVES — only the RT-SIDE delivery was retired.**
Originally P7 threaded `acquireAllowed`/`cooldownActive` onto the per-client
`roundTripper` struct (and the `InstallOnRestConfig`/`UpdateTransportConfig` seam that
built it). The de-fork DELETED the roundTripper + that seam (see retired P6). The
`getCreds(acquireAllowed, cooldownActive, clearOnSuccess)` SIGNATURE AND BODY ARE KEPT
VERBATIM — they are now driven by `GetCredsEager` (P11), the only `getCreds` caller
since the de-fork:

```go
func (a *Authenticator) getCreds(acquireAllowed bool, cooldownActive func() bool, clearOnSuccess func()) (*credentials, error) {
    a.mu.Lock(); defer a.mu.Unlock()
    staleOK := a.cachedCreds != nil && !a.credsExpired()            // P12, below
    if staleOK && !a.remintDueLocked() { return a.cachedCreds, nil }
    if !acquireAllowed || (cooldownActive != nil && cooldownActive()) { // re-queried HERE, under a.mu
        if staleOK { return a.cachedCreds, nil }                    // P12: no downgrade to an error
        return nil, ErrAcquireDisallowed
    }
    // P12 stamps the ATTEMPT and compares the minted token — see P12 below
    if err := a.refreshCredsLocked(); err != nil {
        if staleOK { return a.cachedCreds, nil }                    // P12
        return nil, err
    }
    if clearOnSuccess != nil { clearOnSuccess() } // P9, below
    return a.cachedCreds, nil
}
```

- The Scout `kubernetes` layer maps `errors.Is(err, ErrAcquireDisallowed)` onto its own
  `errSignInExpired` sentinel (the fork must not import the Scout package — vendored
  client-go). `ErrAcquireDisallowed` is EXPORTED so the cross-package `errors.Is`
  compiles. The mapping lives at the Scout layer (`MapAuthFailure`).
- Since the de-fork the gate flags flow from `gateForIntent` (exec_resolve.go) → `GetCredsEager`
  → `getCreds`, NOT from a per-client roundTripper. `acquireAllowed` =
  `backgroundAcquireAllowed` (Background) / `true` (User/Probe); `cooldownActive` is the
  engine-built closure for the background seam (`respectCooldown=true`), nil for
  User/Probe. The single fork cache key is still UNTOUCHED (the flags are call-args, not
  struct/cache state) — token reuse holds by construction.
- The RT-side `roundTripper.{acquireAllowed,cooldownActive,clearOnSuccess}` FIELDS and
  the `cert()`/`maybeRefreshCreds` gate copies were DELETED with the roundTripper.

The re-vendor procedure re-applies P7 as the `getCreds` gate signature/body ONLY (no
roundTripper struct, no `InstallOnRestConfig`/`UpdateTransportConfig` threading).

### P8 — RETIRED (was: `CachedExpiry()` accessor + `SetCachedCredForTest` seam)

P8 added an exported `CachedExpiry()` accessor + a `SetCachedCredForTest` test seam
for a token-age resolver (`execauth.Engine.CachedCredAge`), which
gated a `SilentIfCached` background re-mint on `now − max(exp)`. **The
entire token-age apparatus was deleted** — the signal measured the k8s-token lifetime, not
federation-session liveness, so a dead-session cluster sailed through and re-opened a
browser every tick (storm). The background gate is now BEHAVIORAL (one silent attempt
→ per-cluster cooldown), so `CachedExpiry`/`SetCachedCredForTest` have no consumer and
were removed from `exec.go`. The re-vendor procedure no longer re-applies P8; this slot
is retained only so the patch numbering stays stable across history (the step-4 list
already omits P8).

### P9 — clear-on-silent-success hook — RT-side retired, getCreds hook KEPT

The write-side TWIN of the P7-ext `cooldownActive` read overlay. It moves the
per-cluster cooldown ARM from the (now uniform-300s, too-late) timeout-kill to the
LAUNCH moment (engine `markLaunchCooldown`, fired from the `SetNewCmd` closure).
A healthy sub-second SILENT refresh would then arm the cooldown and never clear it,
leaving a live cluster permanently background-gated (it looks dead though the
session is live). P9 threads a `clearOnSuccess func()` closure that `getCreds` fires
AFTER a successful `refreshCredsLocked`, under `a.mu`, so the engine drops the cooldown
for a silent success.

**The `getCreds` clearOnSuccess hook SURVIVES the de-fork; the roundTripper field +
`maybeRefreshCreds` copy were RETIRED with the roundTripper (see P6/P7).** The hook now
flows `gateForIntent` → `GetCredsEager` → `getCreds`:

```go
func (a *Authenticator) getCreds(acquireAllowed bool, cooldownActive func() bool, clearOnSuccess func()) (*credentials, error) {
    a.mu.Lock(); defer a.mu.Unlock()
    staleOK := a.cachedCreds != nil && !a.credsExpired()
    if staleOK && !a.remintDueLocked() { return a.cachedCreds, nil }             // cached-fresh: NO clear (no launch)
    if !acquireAllowed || (cooldownActive != nil && cooldownActive()) {          // gated: NO clear
        if staleOK { return a.cachedCreds, nil }
        return nil, ErrAcquireDisallowed
    }
    if err := a.refreshCredsLocked(); err != nil {                              // errored: NO clear
        if staleOK { return a.cachedCreds, nil }
        return nil, err
    }
    if clearOnSuccess != nil { clearOnSuccess() }                               // silent success → clear
    return a.cachedCreds, nil
}
```

⚠️ **P12 widened the cached-fresh early return and added two P12 exits, but the
THREE-WAY clearOnSuccess placement above is unchanged**: the clear still fires only after
a real `refreshCredsLocked` success. Note that a re-mint which returns the SAME rejected
token is still a success at this layer, so it DOES clear the cooldown and DOES fire
`onSilentSuccess` — that is what keeps the P12 retry cycle alive across intervals, at the
cost of one fresh cooldown arm (and its WARN) per interval on a broken cluster.

- The closure fires ONLY after a real `refreshCredsLocked` success — NOT on the
  cached-fresh early return (no launch happened; clearing there would race the
  engine's arm/clear lifecycle), NOT on a gated/errored acquire. This three-way
  placement invariant is asserted at the fork layer by
  `TestGetCreds_ClearOnSuccess_FiresAfterSilentRefresh` + `TestGetCredsEager_GateRefusesAndClears`
  (exec_gate_test.go).
- The Scout layer builds the closure internally in the engine (`cooldownClosures`)
  as `func() { engine.ClearCooldown(contextName) }` for the background
  seam (`respectCooldown=true`); the User/Probe path passes `nil`.
- RETIRED with the roundTripper: the `roundTripper.clearOnSuccess` field, the
  `maybeRefreshCreds` clearOnSuccess copy, and the `cert()` nil-pass. The 401-driven
  refresh that `maybeRefreshCreds` performed is now the Scout-side class-aware 401-RT
  (exec_resolve.go), which re-drives `GetCredsEager`/`Refresh` → the SAME `getCreds`
  clearOnSuccess hook.
- No new lock edge: `ClearCooldown` takes the engine `killMu`; the closure runs under
  the fork's `a.mu`. `killMu` is a leaf, so `a.mu → killMu` is the SAME single-direction
  edge `cooldownActive` already established (verified by `go test -race`).

## Accepted behaviour changes (documented, NOT bugs)

- **Stderr capture divergence.** The fork hardcodes `a.stderr = os.Stderr`
  (upstream `newAuthenticator`) and writes plugin stderr to the process's real
  stderr (unbounded); `wrapCmdRunErrorLocked` emits an exit-code-only error with
  NO stderr text. The deleted Scout from-scratch runner captured stderr into a
  bounded writer (`StderrLogMaxBytes()`) and embedded it into `ErrPluginExit`.
  After the swap: (a) plugin stderr lands on Scout's stderr stream, and (b)
  `ErrPluginExit` errors lose the captured stderr diagnostic. Accepted for
  the first version (parity = "credential resolves identically", not "error strings
  identical"). Re-adding bounded capture would mean patching the fork's stderr
  assignment — extra patch surface, deferred. `StderrLogMaxBytes()`
  (`execauth/config.go`) becomes dead-but-harmless (exported, no compile error).

### P10 — per-launch completion callback + setter

The second behavioural patch (after P4), and as thin. The engine needs to
deregister a launch from its per-cluster live-launch registry the instant the
launch's `refreshCredsLocked` returns — but `exec.CommandContext` cancels the
per-launch ctx ONLY on cancel/deadline, so a clean `cmd.Run()` return leaves the
ctx live and an engine-side `<-ctx.Done()` watcher would not fire until the `dur`
deadline (leaking the registry entry / inflating the supersede kill-count). This
patch gives the engine a completion hook the fork fires on every return path.

- **Add** an unexported field `onLaunchDone func()` to the `Authenticator`
  struct (next to `newCmd`). nil = no engine hook (upstream parity).
- **Add** an exported, mutex-guarded `SetOnLaunchDone(fn)` setter: set-if-nil
  **under `a.mu`** — identical hazard/shape to `SetNewCmd` (the fork publishes
  `a` to its cache before the engine installs the hook; an unlocked write races
  the `refreshCredsLocked` read under `a.mu`). Set-if-nil keeps it idempotent.
- **Patch `refreshCredsLocked`** with a single line immediately after the P4
  newCmd build, before `cmd.Env = env`:
  ```go
  if a.onLaunchDone != nil {
      defer a.onLaunchDone()
  }
  ```
  `refreshCredsLocked` holds `a.mu` through every return (success past
  `cmd.Run()`, and all error returns), so the deferred callback fires PROMPTLY
  under `a.mu` on every path. The `cmd.Run()`/credential-decode body is otherwise
  UNCHANGED — the divergence is this one `defer` line plus the field + setter.

### P11 — eager credential carrier `GetCredsEager` + `EagerCred`

Additive, read-only over the launch path. The Scout eager-resolve path
runs the plugin NOW under the Scout-driven launch moment and injects the resolved
credential into NATIVE `rest.Config` fields, instead of baking the fork transport
via P6 (`InstallOnRestConfig`) on the data path. This patch exposes the resolved
credential WITHOUT baking transport.

- **Add** an exported `EagerCred` carrier struct (`Token string`,
  `Cert *tls.Certificate`, `CertData []byte`, `KeyData []byte`). The unexported
  `*credentials` cannot cross the package boundary to `execauth`/`kubernetes`;
  `EagerCred` is the named exported type those packages consume. Cert mode
  preserves BOTH the parsed cert (attach guard) and the PEM CertData/KeyData
  (`rest.Config.TLSClientConfig` form).
- **Add** an exported method `GetCredsEager(acquireAllowed, cooldownActive,
  clearOnSuccess) (*EagerCred, error)` that DELEGATES to the existing `getCreds`
  (the FREE per-Authenticator single-flight under `a.mu`) — it does NOT
  re-implement the launch path and does NOT call `InstallOnRestConfig`. It
  projects the unexported `*credentials` into `EagerCred`, re-encoding the parsed
  `*tls.Certificate` to PEM via the `encodeCertPEM` helper (the fork keeps only the
  parsed form, not the plugin's original PEM strings).
- **Add** an unexported `encodeCertPEM(*tls.Certificate)` helper (cert PEM from the
  DER chain + key PEM via `x509.MarshalPKCS8PrivateKey`).
- The eager path stopped USING P6 on the data path (eager inject); the de-fork then
  DELETED P6 + the roundTripper + `maybeRefreshCreds` entirely (see retired P6/P7/P9).
  Since then, `GetCredsEager` (this patch, P11) is the ONLY credential path — `getCreds` (the
  KEPT gate) has exactly one caller chain: `GetCredsEager` / `EagerCreds.Refresh`.

### P12 — forced re-mint of REJECTED credentials

`credsExpired()` answers "has the token expired", and that is not the question that
decides whether credentials work. A token can be valid by the clock and refused by the
API server — a revoked grant, a rotated signing key. Before P12 nothing could express
that, so `getCreds` served the rejected token from cache until its nominal expiry (up to
an hour for gcloud) and `EagerCreds.Refresh(true)`, despite the name, returned the very
same token. Measured: 18 minutes of a red cluster while `kubectl` answered 200, with zero
plugin launches in between.

- **Add** four fields beside the cache: `rejectedToken` (the token the API refused, `""` =
  no episode), `lastRemintAt` (when the plugin was last ASKED because of a rejection),
  `remintInterval` (the rate limit; `0` disables P12 entirely), `credGen` (changes only
  when the cached token changes).
- **Add** `remintDueLocked()` and widen the cached-fresh early return to
  `staleOK && !remintDueLocked()`.
- **Add** exported `MarkRejected(gen) bool`, `CredGeneration() uint64`,
  `SetRemintInterval(d)` (set-if-zero under `a.mu`, exactly like P4/P10 setters).

**This is NOT retired P8 wearing a new name.** P8 gated background re-mints on the AGE of
the k8s token; that measured token lifetime rather than federation-session liveness, so a
dead-session cluster sailed through it and the whole apparatus was deleted. Here the
trust signal is the **401 itself** — the server's own verdict. The interval decides
nothing about trust; it only bounds how often the plugin may be asked again.

**The retry is a CYCLE, not one shot.** A plugin may serve its own stale cache — measured:
`gcloud auth login` does not invalidate `gke-gcloud-auth-plugin`'s token file, so it keeps
returning the dead token until that file expires. A one-shot re-mint would give up exactly
there and rebuild the sticky lockout in a new place. With the timer the cluster
heals by itself within one interval of the external state being fixed.

**`lastRemintAt` belongs to the Authenticator, not to the episode**, and `MarkRejected`
must never reset it. Some plugins mint a fresh token on every invocation even when the
session behind it is dead (`aws eks get-token` prints a new presigned URL with a new
`X-Amz-Date`). A per-episode timer would be defeated completely by such a plugin: re-mint
→ different token → episode "recovered" → next 401 opens a NEW episode with a zeroed timer
→ one plugin launch per request, forever.

**A rejection never DOWNGRADES a cache hit into an error.** Both P12 exits (gate refusal,
failed refresh) return the cached credentials when `staleOK`. Otherwise a caller with
`acquireAllowed=false` would start receiving `ErrAcquireDisallowed` where it receives
credentials today, and that error takes a different route through `MapAuthFailure` —
different cluster status, different reason.

**KNOWN BOUNDARY — the cycle stops on a cooldown, and that stop is
BOUNDED for Silent.** The cooldown is armed at the START of every launch (`markLaunchCooldown`)
and cleared only after a successful one, so a plugin that exits non-zero (a fully
revoked grant) leaves it armed and the P7 gate then refuses every further re-mint. That
much is unchanged, and P12 still does not reach past the gate: exempting Silent *here*
would be the fix made in the wrong place — one layer too low, without the class
information to do it safely. A re-mint that merely returns the same token is a *success*
at this layer, so it clears the cooldown and the cycle survives, at the cost of one
fresh cooldown arm (and its WARN) per interval on a broken cluster.

What the cooldown TTL changed is the DURATION of that stop. For a **Silent-class** cluster the
gate now carries a finite TTL (`SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS`, default 60s), so
the refusal is bounded rather than permanent. Every other class keeps the zero-time
FOREVER gate, i.e. exactly the behaviour described above.

**Why that is safe for P12, stated precisely.** The TTL is a
**monotone relaxation** of a previously infinite gate: the shut window went from
`arm → explicit clear` to `arm → min(clear, arm+TTL)`, which is strictly a SUBSET, and
`ClearCooldown` was not touched. Therefore the TTL can only make a P12 re-mint arrive EARLIER than it
would have, never later.

⚠️ That argument does **not** rest on P12 and the cooldown being independent — they are
not. They compose SERIALLY inside a single `getCreds`: the P12 cache exit comes first
(opened by `remintNow`), the cooldown gate second. One path, not two separate concerns.
The relaxation is the whole proof, so any future change that makes `ClearCooldown` fire
less often, later, or conditionally invalidates it and must be re-argued from scratch.

**`credGen` is a RACE MARKER, not secret-hiding.** The token already crosses the package
boundary on every request via the exported `EagerCred.Token`; `credGen` exists because the
Scout 401 round-tripper cannot know WHICH token was sent (the injector sets the header
below it, on its own clone), so it snapshots the generation before the request and passes
it to `MarkRejected`. A mismatch means the token was already rotated and the 401 was about
credentials we have replaced. Accepted residual: if the injector legitimately rotates
during the same request, `MarkRejected` no-ops and the episode starts one request later —
an episode always begins from "fresh by time, not rejected", where the injector does not
rotate.

Cert mode is untouched: `credGen` never advances there (no tokens), and the Scout 401-RT
is not installed on the cert path at all.

### P13 — post-start callback with the plugin's pid

The engine can lower a background plugin's scheduling priority (`execauth`
`WithLowPriorityLaunches`). On Windows that is a creation flag set in the P4 factory;
on Unix there is no such flag — priority can only be set on a running process, and
upstream's `cmd.Run()` never hands the process back. This patch gives the engine the
pid between start and wait.

- **Add** an unexported field `onStarted func(pid int)` next to `onLaunchDone`.
  nil = upstream parity.
- **Add** an exported `SetOnStarted(fn)` setter: set-if-nil under `a.mu`, the same
  shape and hazard as `SetNewCmd` / `SetOnLaunchDone`.
- **Patch `refreshCredsLocked`**: `err = cmd.Run()` becomes
  ```go
  err = cmd.Start()
  if err == nil {
      if a.onStarted != nil {
          a.onStarted(cmd.Process.Pid)
      }
      err = cmd.Wait()
  }
  ```
  `exec.Cmd.Run` is exactly `Start`, then `Wait` when `Start` succeeded, so the error
  returned, the calls metric and `wrapCmdRunErrorLocked` see the same values as before.
  The callback runs under `a.mu` and must not block.

## Re-vendor procedure (on client-go upgrade)

1. `DIR=$(go list -m -f '{{.Dir}}' k8s.io/client-go)`
2. Copy `$DIR/plugin/pkg/client/auth/exec/exec.go` and `metrics.go` over the
   vendored files.
3. Re-add the provenance block under the Apache header in each file, bumping the
   version.
4. Re-apply patches **P1–P4 + P7(getCreds-gate only) + P10 + P11 + P12 + P13** above in order.
   **RETIRED slots — do NOT re-apply:** P5 (`Token()` accessor), P6
   (`InstallOnRestConfig`/`UpdateTransportConfig` token-wrap + connrotation dial),
   the P7 RT-SIDE (roundTripper `acquireAllowed`/`cooldownActive` fields + RoundTrip),
   P8 (token-age accessors), the P9 RT-SIDE (roundTripper `clearOnSuccess` field +
   `maybeRefreshCreds`). The de-fork removed the entire roundTripper — auth is EAGER via
   `GetCredsEager` (P11) only. What survives of P7/P9 is the `getCreds(acquireAllowed,
   cooldownActive, clearOnSuccess)` GATE signature + body (re-apply that, NOT the
   roundTripper struct or any `Install/UpdateTransportConfig` threading). Diff the new
   upstream against the previous version first — if upstream moved the launch site (P4),
   changed the cache/metrics shape (P2, P3), or changed `getCreds` (P7, P9), adjust
   accordingly. The vendored `exec.go` no longer imports `rest`/`transport`/`connrotation`/
   `net/http`/`utilnet` — the upstream copy WILL still import them (it has the
   roundTripper); drop those imports when re-applying the de-fork (they become unused
   once P6/RT are not re-applied). A quick check that only the patches differ: diff the
   previous upstream against the old fork and the new upstream against the new fork,
   and compare the two sets of changed lines (sorted, to ignore hunk alignment).
5. `go build ./internal/kubernetes/execfork/... && go vet ./internal/kubernetes/execfork/...`
6. `go test -race ./internal/kubernetes/execfork/...` (SetNewCmd race + nil-guard
   parity unit tests).
7. Update the version row in this file.

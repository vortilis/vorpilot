// config.go — package-local ENV-overridable defaults for the execfork Engine.
//
// All knobs use the SCOUT_EXEC_AUTH_* prefix (note the underscore between
// EXEC and AUTH), aligned with the exec-auth namespace
// (SCOUT_EXEC_AUTH_INTERACTIVE_TIMEOUT_SECONDS,
// SCOUT_EXEC_AUTH_NONINTERACTIVE_TIMEOUT_SECONDS,
// SCOUT_EXEC_AUTH_KILL_GRACE_SECONDS). Keeping a single prefix makes
// `grep SCOUT_EXEC_AUTH` return all exec-auth knobs at once.
//
// ⚠️ HISTORY: the from-scratch Scout LRU credential cache
// was retired in favour of the vendored client-go fork's own per-CM cache
// (internal/kubernetes/execfork). The knobs that served that LRU
// (SCOUT_EXEC_AUTH_REFRESH_MARGIN_SECONDS, SCOUT_EXEC_AUTH_CACHE_CAPACITY,
// SCOUT_EXEC_AUTH_NO_EXPIRY_FALLBACK_SECONDS — expiry/eviction policy) and the
// bounded stderr capture knob (SCOUT_EXEC_AUTH_STDERR_LOG_MAX_BYTES — the fork
// writes plugin stderr to os.Stderr, no Scout-side capture) were DELETED with
// it: the fork owns expiry (Status.ExpirationTimestamp) + singleflight + native
// 401-refresh, so those policies no longer have a consumer.
//
// ENV vars exported by this file:
//
//   - SCOUT_EXEC_AUTH_KILL_GRACE_SECONDS (default 5)
//     cmd.WaitDelay used when ctx is cancelled — grace period before the
//     subprocess is force-killed via SIGKILL (Unix) / TerminateJobObject
//     (Windows). Passed to engineConfigureSubprocess by the engine.
//
//   - SCOUT_EXEC_AUTH_INTERACTIVE_TIMEOUT_SECONDS (default 300)
//     Generous deadline for interactive (browser) sign-in plugins — must
//     exceed the plugin's own login timeout. Used by the execfork Engine
//     for the data-path interactive refresh.
//
//   - SCOUT_EXEC_AUTH_REMINT_INTERVAL_SECONDS (default 60)
//     Minimum gap between re-mints of credentials the API server has REJECTED.
//     It is a rate limit, not a trust signal — the trust signal is the 401 itself
//     (contrast the retired token-age gate, execfork/PATCHES.md P8). The retry is
//     a cycle rather than one shot because a plugin may serve its own stale cache;
//     the cluster then heals within one interval of the external state being fixed.
//     Zero disables the whole apparatus (fork behaviour byte-for-byte upstream).
//
//   - SCOUT_EXEC_AUTH_LAUNCH_SLOT_MAX_HOLD_SECONDS (default 5)
//     How long ONE launch may hold a launch slot when the concurrency limit is
//     armed. Not a kill deadline — the plugin runs on under its 300s ceiling
//     after the slot is force-released. See LaunchSlotMaxHold below.
//
//   - SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS (default 60)
//     How long a background-launch cooldown stays shut for a SILENT-class cluster
//     before expiring by itself. 0 = the FOREVER gate, which is also what
//     every non-Silent class gets. ⚠️ Cadence derived from ValidationInterval; the
//     storm/latency trade-off is NOT measured. See CooldownTTL below.
//
//   - SCOUT_EXEC_AUTH_NONINTERACTIVE_TIMEOUT_SECONDS (default 5)
//     ⚠️ This is NOT a kill deadline. The engine uses a UNIFORM 300s kill
//     (InteractiveTimeout) for EVERY launch so a background-opened sign-in browser is
//     completable instead of being SIGKILLed mid-login. This knob is the ACTIVE early sign-in-expiry DETECT BUDGET: the engine
//     arms a per-cluster timer on-launch (markLaunchCooldown) and, if the cooldown is
//     still armed after this budget, soft-holds + reds the cluster — instead of waiting
//     for the data-plane RPC blocked behind the 300s launch. Default lowered 30→5s
//     (snappy detection; must exceed a healthy silent refresh ~1-2s). ENV name kept.
//
// Implementation note: this package intentionally mirrors getEnvInt from
// internal/config/helpers.go rather than importing internal/config —
// keeps execauth standalone as documented in doc.go. ~5 LOC duplication
// is acceptable for layering hygiene.
package execauth

import (
	"os"
	"strconv"
	"time"
)

// KillGrace returns the cmd.WaitDelay used when ctx is cancelled — the
// grace period before the subprocess is force-killed via SIGKILL (Unix)
// or TerminateJobObject (Windows). Default 5s; ENV override
// SCOUT_EXEC_AUTH_KILL_GRACE_SECONDS.
func KillGrace() time.Duration {
	return time.Duration(getEnvInt("SCOUT_EXEC_AUTH_KILL_GRACE_SECONDS", 5)) * time.Second
}

// InteractiveTimeout returns the generous deadline for interactive (browser)
// sign-in plugins — must exceed the plugin's own login timeout.
// Default 300s; ENV SCOUT_EXEC_AUTH_INTERACTIVE_TIMEOUT_SECONDS.
func InteractiveTimeout() time.Duration {
	return time.Duration(getEnvInt("SCOUT_EXEC_AUTH_INTERACTIVE_TIMEOUT_SECONDS", 300)) * time.Second
}

// NonInteractiveTimeout returns the EARLY sign-in-expiry DETECT BUDGET.
// ⚠️ It is NOT the non-interactive KILL deadline — the engine kills every
// launch at the uniform InteractiveTimeout (300s) ceiling so a background sign-in
// browser can complete. This value is an
// ACTIVE consumer: the engine arms a per-cluster timer on-launch (markLaunchCooldown)
// and, if the cooldown is still armed after this budget, soft-holds + reds the cluster —
// instead of waiting for the data-plane RPC blocked behind the 300s launch. Default 5s
// (snappy: must exceed a healthy silent refresh ~1-2s, well under the 300s ceiling).
// ENV SCOUT_EXEC_AUTH_NONINTERACTIVE_TIMEOUT_SECONDS (name kept for back-compat).
func NonInteractiveTimeout() time.Duration {
	return time.Duration(getEnvInt("SCOUT_EXEC_AUTH_NONINTERACTIVE_TIMEOUT_SECONDS", 5)) * time.Second
}

// RemintInterval returns the minimum gap between re-mints of credentials the API
// server has REJECTED (execfork patch P12). Default 60s; ENV
// SCOUT_EXEC_AUTH_REMINT_INTERVAL_SECONDS. Zero disables the apparatus.
//
// 60s deliberately matches ClusterManager.ValidationInterval: asking more often
// buys nothing (the next validation pass is a minute away anyway). Two accepted
// consequences of that choice, both measured rather than assumed:
//   - the comparison is `>=` against a tick of the same period, so scheduler
//     jitter can push an attempt past a tick and make the observed healing
//     cadence 120s rather than 60s;
//   - a re-mint that returns the same rejected token still counts as a success at
//     the fork layer, so it clears and re-arms the cooldown — one WARN line
//     ("sign-in episode started") per interval per broken cluster, which partly
//     undoes the reduction of that log to once per episode.
func RemintInterval() time.Duration {
	return time.Duration(getEnvInt("SCOUT_EXEC_AUTH_REMINT_INTERVAL_SECONDS", 60)) * time.Second
}

// CooldownTTL returns how long ONE background-launch cooldown stays shut for a
// SILENT-class cluster before it expires by itself. Default 60s; ENV
// SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS. Zero or negative restores the FOREVER
// gate — shut until an explicit ClearCooldown — which is also what every non-Silent
// class gets unconditionally, and what a mis-set knob degrades to.
//
// ⚠️ CADENCE DERIVED, STORM/LATENCY TRADE-OFF NOT MEASURED.
//
// The 60s is derived from ClusterManager.ValidationInterval by exactly the argument
// RemintInterval above uses: re-opening the gate more often than the next validation
// pass buys nothing, because there is no consumer until that pass runs.
//
// The steady-state cost of the launches this permits WAS measured (in a live
// desktop run) and it is HALF the estimate this comment used to carry.
// An IDLE locked Silent cluster relaunches once per TWO passes, not once per pass:
// the gate is armed from INSIDE a pass, so it lapses just after the next pass has
// already sorted its buckets, and that pass skips the cluster; only the one after it
// takes it. Measured cadence was a flat 120s (10:48:53 · 10:50:51 · 10:52:51 · … on a
// 60s TTL and a 60s ValidationInterval), i.e. roughly 4.5 launches per minute on the
// reported 9-locked-cluster kubeconfig, not 9.
//
// The 9/minute figure survives as the UPPER BOUND, and only for SUBSCRIBED clusters:
// a live informer re-mints on its own cadence rather than the pass's, and that was
// measured at about one launch per minute per cluster. So the cost scales with how
// many locked clusters the user is actually looking at, which for the idle-cluster
// case this knob exists to serve is the smaller half.
//
// What is STILL not measured is whether either figure is ACCEPTABLE — that is a
// storm/latency trade-off, and no smoke priced it. This comment remains the only
// place an operator will find that out before turning the knob down. The knob
// degrades gracefully TOWARD today's behaviour as it grows, which is what makes it
// safe to tune in the field.
//
// The >= NonInteractiveTimeout clamp lives in the CONSUMER (gateForIntent, package
// kubernetes), not here and not in LifecycleConfig.Validate(): Validate() is never
// called on the embedded path, which is exactly the desktop path this apparatus
// serves — the same reasoning that put WithMaxConcurrentLaunches's clamp in its own
// option rather than in config validation.
//
// ⚠️ Without the clamp, a TTL below the 5s detect budget STARVES the detect timer.
// Not because the timer would read a lapsed gate — it compares episode
// generations and never consults the gate — but because the lapse itself triggers a
// relaunch, the relaunch opens a FRESH episode, and a fresh episode STOPS and re-arms
// the timer. It restarts every ttl and never completes a budget window, so the early detect stops
// firing for exactly the Silent clusters this knob exists to serve.
func CooldownTTL() time.Duration {
	return time.Duration(getEnvInt("SCOUT_EXEC_AUTH_COOLDOWN_TTL_SECONDS", 60)) * time.Second
}

// LaunchSlotMaxHold returns how long ONE exec-plugin launch may hold a launch
// slot when the concurrency limit is armed. Default 5s; ENV
// SCOUT_EXEC_AUTH_LAUNCH_SLOT_MAX_HOLD_SECONDS.
//
// This is NOT a kill deadline and NOT a timeout: the plugin keeps running under
// its own 300s ceiling (InteractiveTimeout) after the slot is force-released.
// It is the "startup window" — the slice of a launch that actually costs CPU
// (process spawn, Python/gcloud interpreter start, imports). A plugin blocked on
// a browser or on the network costs nothing, so holding a slot for it would only
// head-of-line-block every other cluster.
//
// The value is what turns a concurrency cap into a rate guarantee: admission is
// >= width/LaunchSlotMaxHold launches per second NO MATTER how many plugins hang.
//
// ⚠️ Deliberately NOT reusing NonInteractiveTimeout, though both default to 5s:
// that one is the sign-in-expiry detect budget, and someone lowering it for
// snappier detection must not silently shrink this window.
func LaunchSlotMaxHold() time.Duration {
	return time.Duration(getEnvInt("SCOUT_EXEC_AUTH_LAUNCH_SLOT_MAX_HOLD_SECONDS", 5)) * time.Second
}

// ReaperInterval returns the daily-scan interval for the abandoned-plugin
// OS-reaper. The reaper enumerates Scout exec-plugin
// descendants by the durable env marker and kills any older than
// ReaperThreshold. Default 86400s (24h); ENV SCOUT_EXEC_REAPER_INTERVAL_SECONDS.
func ReaperInterval() time.Duration {
	return time.Duration(getEnvInt("SCOUT_EXEC_REAPER_INTERVAL_SECONDS", 86400)) * time.Second
}

// ReaperThreshold returns the process-age floor above which a marked exec-plugin
// process is treated as ABANDONED and reaped. Default 14400s
// (4h). ⚠️ This floor MUST safely exceed InteractiveTimeout (300s) — the reaper
// is a backstop for hours-old orphans, NOT the in-flight kill path; the engine's
// 300s deadline handles a legitimately-slow interactive login. ENV
// SCOUT_EXEC_REAPER_THRESHOLD_SECONDS.
func ReaperThreshold() time.Duration {
	return time.Duration(getEnvInt("SCOUT_EXEC_REAPER_THRESHOLD_SECONDS", 14400)) * time.Second
}

// getEnvInt is a local mirror of internal/config/helpers.go:getEnvInt.
// The execauth package is intentionally self-contained (no dependency
// on internal/config) per the Layer-1 standalone contract documented
// in doc.go.
func getEnvInt(name string, def int) int {
	if value := os.Getenv(name); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			return parsed
		}
	}
	return def
}

// exec_remint_test.go — unit coverage for Scout patch P12: forced
// re-mint of credentials the API server REJECTED, and the rate limit that keeps
// the retry a cycle instead of a storm.
//
// WHY P12 EXISTS. credsExpired() answers "has the token expired", which is not the
// question that decides whether credentials work: a token can be valid by the clock
// and refused by the server. Before P12 getCreds served the rejected token from
// cache until its nominal expiry — up to an hour for gcloud — so a cluster sat red
// while kubectl answered 200, with zero plugin launches in between.
//
// THE THREE PROPERTIES THAT ARE EASY TO GET WRONG, one test each:
//
//  1. The retry is a CYCLE. A plugin may serve its own stale cache and keep
//     returning the same dead token; giving up there rebuilds the sticky lockout in
//     a new place. BarrenThenRecovers pins that the cluster still heals when
//     the external state is fixed later.
//  2. The rate limit belongs to the AUTHENTICATOR, not to the episode. Plugins that
//     mint a fresh token per invocation (`aws eks get-token`) would otherwise close
//     and reopen episodes forever, resetting the timer each time — one launch per
//     request. RotatingTokenPluginStillRateLimited pins that.
//  3. A rejection never DOWNGRADES a cache hit into an error, or callers that are
//     not allowed to acquire start getting ErrAcquireDisallowed where they get
//     credentials today — a different route through MapAuthFailure, i.e. a different
//     cluster status. NeverDowngradesCacheHitToError pins that.
//
// White-box (package execfork) so a case can stamp cachedCreds/exp, drive the clock
// and count launches, exactly like exec_gate_test.go. POSIX-only for the same reason
// tokenAuth there is: the plugin is an `sh -c printf` script.
package execfork

import (
	"os/exec"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/pkg/apis/clientauthentication"
	"k8s.io/client-go/tools/clientcmd/api"
)

// credScript emits a valid v1 ExecCredential carrying tok, with no expiry — the
// cache-freshness of the RESULT is not what these cases are about.
func credScript(tok string) string {
	return `printf '{"kind":"ExecCredential","apiVersion":"client.authentication.k8s.io/v1","status":{"token":"` + tok + `"}}'`
}

// remintAuth builds a cache-backed *Authenticator whose plugin emits a token chosen
// per launch by tok(n) (n is 1-based), with a frozen clock the case advances by
// hand. Returns the authenticator, the launch counter, and the clock knob.
//
// The newCmd factory ignores the name/args it is handed and runs its own script:
// that is what lets one Authenticator return a different token on each launch,
// which is the whole point of the barren / rotating cases.
func remintAuth(t *testing.T, interval time.Duration, tok func(launch int) string) (*Authenticator, *atomic.Int32, func(time.Duration)) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("token-emitting shell plugin is POSIX-only")
	}
	cfg := &api.ExecConfig{
		Command:            "sh",
		Args:               []string{"-c", "true"},
		APIVersion:         "client.authentication.k8s.io/v1",
		InteractiveMode:    api.NeverExecInteractiveMode,
		ProvideClusterInfo: true,
	}
	cluster := &clientauthentication.Cluster{
		Server:                   "https://example.com:6443",
		CertificateAuthorityData: []byte(testCAData),
	}
	a, err := NewAuthenticator(NewCache(), cfg, cluster)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}

	clk := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return clk }
	advance := func(d time.Duration) { clk = clk.Add(d) }

	var launches atomic.Int32
	a.SetNewCmd(func(name string, args ...string) *exec.Cmd {
		n := int(launches.Add(1))
		return exec.Command("sh", "-c", credScript(tok(n)))
	})
	a.SetRemintInterval(interval)
	return a, &launches, advance
}

// rejectNow puts the authenticator into an open rejection episode over the token
// currently cached, the way the Scout 401 round-tripper does.
func rejectNow(t *testing.T, a *Authenticator) {
	t.Helper()
	if !a.MarkRejected(a.CredGeneration()) {
		t.Fatalf("fixture: MarkRejected must open an episode over the cached token")
	}
}

// cacheToken stamps a non-expiring cached credential — "fresh by the clock", which
// is precisely the state in which the rejection problem bites.
func cacheToken(a *Authenticator, tok string) {
	a.cachedCreds = &credentials{token: tok}
	a.exp = time.Time{} // zero == never expires by time (credsExpired short-circuits)
}

// TestRemint_RejectedWithinInterval_NoLaunch: an open episode does NOT mean "ask the
// plugin on every call". Between attempts the cached (rejected) credential is still
// served, so a dead session cannot turn every request into a launch.
//
// ⚠️ MUTATION-VERIFIED. Mutation: make remintDueLocked ignore the clock (`return
// true` once an episode is open) — the plugin launches on this call and the case
// FAILS, together with RotatingTokenPluginStillRateLimited. Reverted afterwards.
func TestRemint_RejectedWithinInterval_NoLaunch(t *testing.T) {
	a, launches, _ := remintAuth(t, time.Minute, func(int) string { return "tok-new" })
	cacheToken(a, "tok-dead")
	rejectNow(t, a)
	a.lastRemintAt = a.now().Add(-30 * time.Second) // asked 30s ago, interval is 60s

	creds, err := a.getCreds(true, nil, nil)
	if err != nil {
		t.Fatalf("within the interval the cached credential must still be served: %v", err)
	}
	if creds.token != "tok-dead" {
		t.Fatalf("token = %q, want the cached one — no launch was due", creds.token)
	}
	if n := launches.Load(); n != 0 {
		t.Fatalf("rate limit must suppress the launch, launches=%d", n)
	}
}

// TestRemint_RejectedAfterInterval_Relaunches: once the interval has passed the
// plugin IS asked again — this is the half that makes the retry a cycle.
//
// ⚠️ MUTATION-VERIFIED, two of them. Dropping `!remintNow` from the cached-fresh
// early return makes this case FAIL (with five others); so does the tempting
// "only ever try once per episode" shape — `if !a.lastRemintAt.IsZero() { return
// false }` in remintDueLocked — which also kills BarrenThenRecovers. Both reverted.
func TestRemint_RejectedAfterInterval_Relaunches(t *testing.T) {
	a, launches, advance := remintAuth(t, time.Minute, func(int) string { return "tok-new" })
	cacheToken(a, "tok-dead")
	rejectNow(t, a)
	a.lastRemintAt = a.now()
	advance(61 * time.Second)

	creds, err := a.getCreds(true, nil, nil)
	if err != nil {
		t.Fatalf("getCreds after the interval: %v", err)
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("exactly one launch expected after the interval, launches=%d", n)
	}
	if creds.token != "tok-new" {
		t.Fatalf("token = %q, want the freshly minted one", creds.token)
	}
}

// TestRemint_FreshTokenClearsRejection: a plugin that produces a DIFFERENT token
// ends the episode and advances the generation (the generation is what makes the
// round-tripper's marking race-safe).
//
// ⚠️ MUTATION-VERIFIED. Mutation: delete the `rejectedToken = ""` clear entirely —
// the episode never ends, and this case fails together with BarrenThenRecovers and
// RotatingTokenPluginStillRateLimited. Reverted afterwards.
func TestRemint_FreshTokenClearsRejection(t *testing.T) {
	a, _, _ := remintAuth(t, time.Minute, func(int) string { return "tok-new" })
	cacheToken(a, "tok-dead")
	rejectNow(t, a)
	genBefore := a.CredGeneration()

	if _, err := a.getCreds(true, nil, nil); err != nil {
		t.Fatalf("getCreds: %v", err)
	}
	if a.rejectedToken != "" {
		t.Fatalf("a different token must END the episode, rejectedToken=%q", a.rejectedToken)
	}
	if a.CredGeneration() == genBefore {
		t.Fatalf("the generation must advance when the cached token changes")
	}
}

// TestRemint_SameTokenKeepsRejection: a plugin serving its own stale cache returns
// the token that was just refused. The episode must STAY open — clearing it would
// declare the cluster healthy moments before the next 401 — and the generation must
// NOT move, because the credential did not.
//
// ⚠️ MUTATION-VERIFIED. Mutation: clear rejectedToken unconditionally after a
// successful refresh (i.e. drop the token comparison) — this case and
// BarrenThenRecovers FAIL. Reverted afterwards.
func TestRemint_SameTokenKeepsRejection(t *testing.T) {
	a, launches, _ := remintAuth(t, time.Minute, func(int) string { return "tok-dead" })
	cacheToken(a, "tok-dead")
	rejectNow(t, a)
	genBefore := a.CredGeneration()

	if _, err := a.getCreds(true, nil, nil); err != nil {
		t.Fatalf("getCreds: %v", err)
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("the plugin must have been asked, launches=%d", n)
	}
	if a.rejectedToken != "tok-dead" {
		t.Fatalf("the same token must KEEP the episode open, rejectedToken=%q", a.rejectedToken)
	}
	if a.CredGeneration() != genBefore {
		t.Fatalf("the generation must not move when the token did not change")
	}
}

// TestRemint_BarrenThenRecovers is the case the requirement was written for: the
// plugin serves its own stale cache twice, then that cache is fixed externally, and
// the cluster heals BY ITSELF on the next interval — no click, no restart.
//
// This is what separates a rate limit from "we gave up": the state is "when did we
// last ask", never "the plugin cannot help".
//
// ⚠️ MUTATION-VERIFIED, and this is the one that matters most. Mutation: the "stop
// after the first attempt" shape — `if !a.lastRemintAt.IsZero() { return false }` in
// remintDueLocked, which is exactly what "we already asked, the plugin cannot help"
// would look like in code. The third phase never launches and this case FAILS (with
// RejectedAfterInterval_Relaunches). Reverted afterwards.
func TestRemint_BarrenThenRecovers(t *testing.T) {
	a, launches, advance := remintAuth(t, time.Minute, func(n int) string {
		if n < 3 {
			return "tok-dead" // the plugin is serving its own stale cache
		}
		return "tok-alive" // ...which someone finally dropped
	})
	cacheToken(a, "tok-dead")
	rejectNow(t, a)

	for i := 1; i <= 2; i++ {
		if _, err := a.getCreds(true, nil, nil); err != nil {
			t.Fatalf("barren attempt %d: %v", i, err)
		}
		if a.rejectedToken != "tok-dead" {
			t.Fatalf("attempt %d: episode must stay open while the plugin is barren", i)
		}
		advance(61 * time.Second)
	}

	creds, err := a.getCreds(true, nil, nil)
	if err != nil {
		t.Fatalf("recovery attempt: %v", err)
	}
	if n := launches.Load(); n != 3 {
		t.Fatalf("three attempts expected (two barren, one good), launches=%d", n)
	}
	if a.rejectedToken != "" {
		t.Fatalf("the episode must end once the plugin produces a working token")
	}
	if creds.token != "tok-alive" {
		t.Fatalf("token = %q, want the recovered one", creds.token)
	}
}

// TestRemint_RotatingTokenPluginStillRateLimited: some plugins mint a brand-new
// token on EVERY invocation even when the session behind it is dead — `aws eks
// get-token` prints a fresh presigned URL with a new X-Amz-Date. Each of those
// closes one episode and the next 401 opens another, so an interval owned by the
// EPISODE would be reset forever and never consulted: one plugin launch per request.
//
// The interval belongs to the Authenticator, so the second episode is still rate
// limited.
//
// ⚠️ MUTATION-VERIFIED. Mutation: reset lastRemintAt inside MarkRejected ("first
// attempt of an episode is immediate") — the second episode launches at once and
// this case FAILS, together with MarkRejectedDoesNotTouchTimer. Ignoring the clock
// in remintDueLocked breaks it too. Both reverted afterwards.
func TestRemint_RotatingTokenPluginStillRateLimited(t *testing.T) {
	rotating := func(n int) string { return "tok-rotating-" + string(rune('a'+n)) }
	a, launches, _ := remintAuth(t, time.Minute, rotating)
	cacheToken(a, "tok-dead")

	rejectNow(t, a)
	if _, err := a.getCreds(true, nil, nil); err != nil { // episode 1: launches, rotates, closes
		t.Fatalf("first episode: %v", err)
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("first episode must launch once, launches=%d", n)
	}
	if a.rejectedToken != "" {
		t.Fatalf("a rotated token ends episode 1")
	}

	// The rotated token is refused as well — the session, not the token, is dead.
	rejectNow(t, a)
	if _, err := a.getCreds(true, nil, nil); err != nil {
		t.Fatalf("second episode: %v", err)
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("the second episode must still be rate limited, launches=%d", n)
	}
}

// TestRemint_MarkRejectedDoesNotTouchTimer is the unit-level twin of the case above:
// opening an episode must not reset the rate limit, whatever else it does.
func TestRemint_MarkRejectedDoesNotTouchTimer(t *testing.T) {
	a, _, _ := remintAuth(t, time.Minute, func(int) string { return "tok-new" })
	cacheToken(a, "tok-dead")
	stamp := a.now().Add(-10 * time.Second)
	a.lastRemintAt = stamp

	rejectNow(t, a)

	if !a.lastRemintAt.Equal(stamp) {
		t.Fatalf("MarkRejected moved the rate-limit stamp: %v != %v", a.lastRemintAt, stamp)
	}
}

// TestRemint_MarkRejectedStaleGen_NoOp: a 401 that arrives after the credential was
// rotated is about a token we have already replaced. Marking then would condemn a
// perfectly good token — a needless launch and a red window.
//
// ⚠️ MUTATION-VERIFIED. Mutation: drop the `a.credGen != gen` comparison from
// MarkRejected — the stale generation marks the cached token and this case FAILS
// alone. Reverted afterwards.
func TestRemint_MarkRejectedStaleGen_NoOp(t *testing.T) {
	a, _, _ := remintAuth(t, time.Minute, func(int) string { return "tok-new" })
	cacheToken(a, "tok-dead")

	if a.MarkRejected(a.CredGeneration() + 1) {
		t.Fatalf("a stale generation must not open an episode")
	}
	if a.rejectedToken != "" {
		t.Fatalf("nothing may be marked on a stale generation, rejectedToken=%q", a.rejectedToken)
	}
}

// TestRemint_NeverDowngradesCacheHitToError covers BOTH P12 fall-throughs: a caller
// the gate refuses, and a refresh that fails. Today such a caller is served the
// cached credential (the early return sits above the gate); with the re-mint it must STILL
// be served it, or ErrAcquireDisallowed starts appearing where credentials used to,
// and that error travels a different route through MapAuthFailure — different
// cluster status, different reason.
//
// ⚠️ MUTATION-VERIFIED, each half separately. Dropping the staleOK fallback at the
// gate fails `gate refuses` (and CooldownStillWinsAndStopsTheCycle); dropping it on
// the refresh-error path fails `refresh fails` alone. Both reverted afterwards.
func TestRemint_NeverDowngradesCacheHitToError(t *testing.T) {
	t.Run("gate refuses", func(t *testing.T) {
		a, launches, _ := remintAuth(t, time.Minute, func(int) string { return "tok-new" })
		cacheToken(a, "tok-dead")
		rejectNow(t, a)

		creds, err := a.getCreds(false, nil, nil) // acquireAllowed=false
		if err != nil {
			t.Fatalf("a refused acquire must not downgrade a cache hit to an error: %v", err)
		}
		if creds.token != "tok-dead" {
			t.Fatalf("token = %q, want the cached one", creds.token)
		}
		if n := launches.Load(); n != 0 {
			t.Fatalf("the gate must still prevent the launch, launches=%d", n)
		}
	})

	t.Run("refresh fails", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("shell plugin is POSIX-only")
		}
		cfg := &api.ExecConfig{
			Command: "sh", Args: []string{"-c", "true"},
			APIVersion:         "client.authentication.k8s.io/v1",
			InteractiveMode:    api.NeverExecInteractiveMode,
			ProvideClusterInfo: true,
		}
		cluster := &clientauthentication.Cluster{
			Server:                   "https://example.com:6443",
			CertificateAuthorityData: []byte(testCAData),
		}
		a, err := NewAuthenticator(NewCache(), cfg, cluster)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		var launches atomic.Int32
		a.SetNewCmd(func(name string, args ...string) *exec.Cmd {
			launches.Add(1)
			return exec.Command("false") // the plugin exits non-zero
		})
		a.SetRemintInterval(time.Minute)
		cacheToken(a, "tok-dead")
		rejectNow(t, a)

		creds, gerr := a.getCreds(true, nil, nil)
		if gerr != nil {
			t.Fatalf("a failed re-mint must not downgrade a cache hit to an error: %v", gerr)
		}
		if creds.token != "tok-dead" {
			t.Fatalf("token = %q, want the cached one", creds.token)
		}
		if n := launches.Load(); n != 1 {
			t.Fatalf("the plugin must have been attempted, launches=%d", n)
		}
		if a.rejectedToken != "tok-dead" {
			t.Fatalf("a failed attempt keeps the episode open")
		}
	})
}

// TestRemint_CooldownStillWinsAndStopsTheCycle pins the composition with the cooldown TTL.
// While the cooldown gate is SHUT, it wins: a due re-mint is refused and the cached
// (rejected) token is served, with the episode left open. That much is unchanged.
//
// What the cooldown TTL changed is the DURATION of "shut". For a Silent-class cluster the gate
// now carries a finite TTL, so the refusal below is bounded rather than permanent —
// see TestRemint_TTLNeverDelaysAReMint for the other half. P12 deliberately still does
// not reach past the gate: exempting Silent here would be the TTL fix made in the wrong
// place, one layer too low and without the class information to do it safely.
//
// ⚠️ MUTATION-VERIFIED, with a NEW mutation. The old one — appending `&& !remintNow` to
// the gate condition — no longer distinguishes anything, because it is close to
// what the cooldown TTL does, only at the right layer and class-scoped. The new mutation is: make
// getCreds consult cooldownActive only when `staleOK` is false. The gate then stops
// applying on exactly the path this case drives, the launch happens, and this case
// FAILS. Reverted afterwards.
func TestRemint_CooldownStillWinsAndStopsTheCycle(t *testing.T) {
	a, launches, _ := remintAuth(t, time.Minute, func(int) string { return "tok-new" })
	cacheToken(a, "tok-dead")
	rejectNow(t, a)

	creds, err := a.getCreds(true, func() bool { return true }, nil)
	if err != nil {
		t.Fatalf("cooldown must serve the cache, not an error: %v", err)
	}
	if creds.token != "tok-dead" {
		t.Fatalf("token = %q, want the cached one", creds.token)
	}
	if n := launches.Load(); n != 0 {
		t.Fatalf("an armed cooldown must still block the plugin, launches=%d", n)
	}
	if a.rejectedToken != "tok-dead" {
		t.Fatalf("the episode stays open — it is the cooldown that stops the retry, not the rejection")
	}
}

// TestRemint_IntervalZeroLeavesNoState: with the apparatus off, MarkRejected must
// leave nothing behind. A stored rejectedToken that nothing can ever clear would be
// a latent lockout waiting for the knob to be turned on.
//
// ⚠️ MUTATION-VERIFIED. Mutation: drop the `remintInterval <= 0` guard from
// MarkRejected — the episode is recorded with no way out and this case FAILS alone.
// Reverted afterwards.
func TestRemint_IntervalZeroLeavesNoState(t *testing.T) {
	a, launches, _ := remintAuth(t, 0, func(int) string { return "tok-new" })
	cacheToken(a, "tok-dead")

	if a.MarkRejected(a.CredGeneration()) {
		t.Fatalf("a disabled apparatus must not open episodes")
	}
	if a.rejectedToken != "" {
		t.Fatalf("no state may be left behind, rejectedToken=%q", a.rejectedToken)
	}

	creds, err := a.getCreds(true, nil, nil)
	if err != nil {
		t.Fatalf("getCreds: %v", err)
	}
	if creds.token != "tok-dead" || launches.Load() != 0 {
		t.Fatalf("with P12 off the cached credential is served without a launch (token=%q launches=%d)",
			creds.token, launches.Load())
	}
}

// TestRemint_TTLNeverDelaysAReMint is the "the new shut window is a subset
// of the old one" invariant as a test. The cooldown TTL is a
// MONOTONE RELAXATION of a previously infinite gate, so it can only make a
// re-mint arrive EARLIER than it would have, never later.
//
// The shut window went from "arm → explicit clear" to "arm → min(clear, arm+TTL)",
// which is strictly a SUBSET, and ClearCooldown was not touched. Modelled here by a
// cooldownActive closure that opens once the gate's deadline has passed — exactly what
// cooldownClosures hands the fork in production. The re-mint that the unbounded gate
// would never have reached is reached here.
//
// ⚠️ Note what this does NOT claim. P12 and the cooldown are NOT independent of each
// other — that framing was refuted. They compose SERIALLY inside one getCreds: the P12
// cache exit comes first, the cooldown gate second, on one path. The conclusion
// survives only on the relaxation argument above.
//
// ⚠️ AND WHAT THIS CASE DOES NOT PIN. It asserts ONE half of the invariant: that a gate which
// opens lets the re-mint through. It never calls ClearCooldown — it flips a boolean —
// so it would stay GREEN if ClearCooldown were made conditional, which is the change
// the invariant most fears. The SUBSET half lives elsewhere, deliberately, and
// whoever questions it must look at all three:
//
//   - this case                                     — a gate that opens is honoured;
//   - TestEngine_Cooldown_ClearEndsTheEpisode       — ClearCooldown still drops the gate;
//   - ClearCooldown's body, which has no `if`       — it drops the gate
//     UNCONDITIONALLY, which is the property that makes the new shut window a subset.
//
// Do not restate this case's name as proof of the whole invariant. It is named for the
// conclusion, and it tests the half that a test can reach.
//
// ⚠️ MUTATION-VERIFIED. Mutation: make the gate closure return true unconditionally
// (the old FOREVER gate). The re-mint is then never reached and this case FAILS,
// while TestRemint_CooldownStillWinsAndStopsTheCycle above stays green. Reverted.
func TestRemint_TTLNeverDelaysAReMint(t *testing.T) {
	a, launches, _ := remintAuth(t, time.Minute, func(int) string { return "tok-new" })
	cacheToken(a, "tok-dead")
	rejectNow(t, a)

	// The gate as the engine builds it under a finite TTL: shut, then open once the
	// deadline passes. Flipping the flag stands in for the deadline elapsing.
	gateShut := true
	cooldownActive := func() bool { return gateShut }

	if _, err := a.getCreds(true, cooldownActive, nil); err != nil {
		t.Fatalf("while the gate is shut the cache must be served: %v", err)
	}
	if n := launches.Load(); n != 0 {
		t.Fatalf("precondition: the shut gate must have blocked the launch, launches=%d", n)
	}

	gateShut = false // the TTL lapsed; under the unbounded gate this moment never arrives

	creds, err := a.getCreds(true, cooldownActive, nil)
	if err != nil {
		t.Fatalf("after the TTL lapsed the re-mint must run: %v", err)
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("the TTL must have let exactly one re-mint through, launches=%d", n)
	}
	if creds.token != "tok-new" {
		t.Fatalf("token = %q, want the re-minted one — the lockout is now bounded", creds.token)
	}
}

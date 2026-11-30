// exec_gate_test.go — unit coverage for the P7 acquireAllowed no-acquire gate.
// Verifies getCreds' gate decision in isolation: a
// no-acquire call on expired creds returns ErrAcquireDisallowed WITHOUT running
// the plugin (zero browser); an acquire-allowed call on expired creds DOES run
// the plugin (launch counter == 1); fresh creds are served for both without a
// launch. Package execfork (white-box) so the test can set cachedCreds/exp and
// inject a counting newCmd factory.
//
// The fork is class-AGNOSTIC: it gates purely on (expired && !acquireAllowed).
// The LikelyInteractive-only policy is enforced at the Scout layer, so
// at the fork level the "silent classes pass" contract is modelled as
// acquireAllowed=true (which this file's acquire-allowed case covers).
package execfork

import (
	"errors"
	"os/exec"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/pkg/apis/clientauthentication"
	"k8s.io/client-go/tools/clientcmd/api"
)

// gateAuth builds a real cache-backed *Authenticator (now/interactiveFunc set by
// NewAuthenticator) and installs a counting newCmd factory so the test can prove
// whether refreshCredsLocked launched the plugin. The factory returns a
// trivially-succeeding command ("true"); the subsequent decode failure is
// irrelevant — the launch COUNT (not the refresh outcome) is what the gate test
// asserts. Returns the authenticator and a pointer to the launch counter.
func gateAuth(t *testing.T) (*Authenticator, *atomic.Int32) {
	t.Helper()
	// newSeamTestAuthenticator (lazy-seam helper) was deleted with the
	// InstallOnRestConfig tests — build the cache-backed authenticator inline.
	cfg := &api.ExecConfig{
		Command:            "true",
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
		return exec.Command("true")
	})
	return a, &launches
}

// expiredCreds stamps a non-nil cachedCreds with an expiry in the past, so
// credsExpired() is true and getCreds takes the refresh-or-gate branch.
func expiredCreds(a *Authenticator) {
	a.cachedCreds = &credentials{token: "stale"}
	a.exp = a.now().Add(-1 * time.Hour)
}

// freshCreds stamps a non-nil cachedCreds with a future expiry, so
// credsExpired() is false and getCreds serves the cache regardless of the flag.
func freshCreds(a *Authenticator) {
	a.cachedCreds = &credentials{token: "fresh"}
	a.exp = a.now().Add(1 * time.Hour)
}

// TestGetCreds_NoAcquireOnExpired_RefusesPlugin: getCreds(false) on expired creds
// returns ErrAcquireDisallowed and does NOT run the plugin (zero browser). This
// is the storm kill: a background LikelyInteractive relist refuses to acquire.
func TestGetCreds_NoAcquireOnExpired_RefusesPlugin(t *testing.T) {
	a, launches := gateAuth(t)
	expiredCreds(a)

	creds, err := a.getCreds(false, nil, nil)
	if !errors.Is(err, ErrAcquireDisallowed) {
		t.Fatalf("getCreds(false) on expired creds must return ErrAcquireDisallowed, got creds=%v err=%v", creds, err)
	}
	if n := launches.Load(); n != 0 {
		t.Fatalf("no-acquire gate must NOT run the plugin (zero browser), launches=%d", n)
	}
}

// TestGetCreds_AcquireAllowedOnExpired_RunsPlugin: getCreds(true) on expired creds
// runs refreshCredsLocked → the plugin launches exactly once. (The refresh then
// fails on decode because the stub command emits no ExecCredential — irrelevant;
// the gate let the acquire THROUGH, which is what the probe path needs.)
func TestGetCreds_AcquireAllowedOnExpired_RunsPlugin(t *testing.T) {
	a, launches := gateAuth(t)
	expiredCreds(a)

	_, err := a.getCreds(true, nil, nil)
	if errors.Is(err, ErrAcquireDisallowed) {
		t.Fatalf("getCreds(true) must NOT be gated — it must run the plugin, got ErrAcquireDisallowed")
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("acquire-allowed path must launch the plugin exactly once, launches=%d", n)
	}
}

// TestGetCreds_FreshCreds_ServedWithoutLaunch: non-expired cached creds are served
// for BOTH getCreds(false) and getCreds(true) with zero launches — the gate only
// fires on the expired branch.
func TestGetCreds_FreshCreds_ServedWithoutLaunch(t *testing.T) {
	a, launches := gateAuth(t)
	freshCreds(a)

	for _, allowed := range []bool{false, true} {
		creds, err := a.getCreds(allowed, nil, nil)
		if err != nil {
			t.Fatalf("getCreds(%v) on fresh creds must succeed, got %v", allowed, err)
		}
		if creds == nil || creds.token != "fresh" {
			t.Fatalf("getCreds(%v) must serve the cached fresh creds, got %v", allowed, creds)
		}
	}
	if n := launches.Load(); n != 0 {
		t.Fatalf("fresh creds must be served without any plugin launch, launches=%d", n)
	}
}

// TestGetCreds_CooldownOverlay_RefusesReusedClient (P7 ext): a client built
// acquireAllowed=true whose cluster has since entered the post-timeout-kill
// cooldown must be refused on its NEXT acquire — the build-once-reuse storm cap.
// The cooldown is a DYNAMIC closure re-queried INSIDE getCreds (not the static
// acquireAllowed baked at build time), so a long-lived reused roundTripper sees
// it; clearing the cooldown (e.g. ProbeCluster success) lets the next acquire
// through via the SAME closure.
func TestGetCreds_CooldownOverlay_RefusesReusedClient(t *testing.T) {
	a, launches := gateAuth(t)
	expiredCreds(a)

	inCooldown := true
	cd := func() bool { return inCooldown }

	creds, err := a.getCreds(true, cd, nil)
	if !errors.Is(err, ErrAcquireDisallowed) {
		t.Fatalf("acquireAllowed=true + cooldown active must refuse (ErrAcquireDisallowed), got creds=%v err=%v", creds, err)
	}
	if n := launches.Load(); n != 0 {
		t.Fatalf("cooldown gate must NOT run the plugin (zero browser), launches=%d", n)
	}

	// Cooldown cleared → the dynamic re-query now lets the acquire through.
	inCooldown = false
	if _, err := a.getCreds(true, cd, nil); errors.Is(err, ErrAcquireDisallowed) {
		t.Fatalf("after cooldown cleared, getCreds must run the plugin, got ErrAcquireDisallowed")
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("post-cooldown acquire must launch the plugin exactly once, launches=%d", n)
	}
}

// TestGetCreds_NilCooldown_BypassesCooldown (P7 ext, lockout-guard): the
// ProbeCluster path installs the fork with cooldownActive=nil so the explicit
// re-auth click is NEVER refused by a cooldown — otherwise the probe (which alone
// clears the cooldown) could never succeed → permanent lockout. A nil closure must
// behave exactly like the plain acquireAllowed=true path: run the plugin.
func TestGetCreds_NilCooldown_BypassesCooldown(t *testing.T) {
	a, launches := gateAuth(t)
	expiredCreds(a)

	if _, err := a.getCreds(true, nil, nil); errors.Is(err, ErrAcquireDisallowed) {
		t.Fatalf("nil cooldownActive (probe path) must bypass cooldown and run the plugin, got ErrAcquireDisallowed")
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("probe-path acquire must launch the plugin exactly once, launches=%d", n)
	}
}

// tokenAuth builds a real cache-backed *Authenticator whose plugin EMITS a valid
// ExecCredential token, so refreshCredsLocked returns nil (a genuine silent
// success — what clearOnSuccess fires on). The gateAuth harness above runs the
// trivial "true" command (empty stdout → decode error), so it cannot model a
// successful refresh; the P9 write-side tests need a real silent success. POSIX
// only (uses an `sh -c printf` token plugin, mirroring exec_test.go's tokenScript).
func tokenAuth(t *testing.T) *Authenticator {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("token-emitting shell plugin is POSIX-only")
	}
	tokenScript := `printf '{"kind":"ExecCredential","apiVersion":"client.authentication.k8s.io/v1","status":{"token":"tok-p9"}}'`
	cfg := &api.ExecConfig{
		Command:            "sh",
		Args:               []string{"-c", tokenScript},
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
	return a
}

// TestGetCreds_ClearOnSuccess_FiresAfterSilentRefresh (P9): the write-side
// twin of the cooldownActive overlay. A successful silent refresh under a.mu must
// fire the clearOnSuccess closure (so the on-launch cooldown is dropped),
// but ONLY after a real refresh: a cached-fresh early return runs no launch and
// must NOT clear, and a gated/errored acquire must NOT clear.
func TestGetCreds_ClearOnSuccess_FiresAfterSilentRefresh(t *testing.T) {
	a := tokenAuth(t)
	expiredCreds(a)

	cleared := 0
	clearOnSuccess := func() { cleared++ }

	// (1) successful silent refresh → clearOnSuccess fires exactly once.
	if _, err := a.getCreds(true, nil, clearOnSuccess); err != nil {
		t.Fatalf("acquireAllowed silent refresh must succeed, got %v", err)
	}
	if cleared != 1 {
		t.Fatalf("clearOnSuccess must fire once after a successful refresh, fired=%d", cleared)
	}

	// (2) cached-fresh early return (creds now valid) → NO additional clear.
	if _, err := a.getCreds(true, nil, clearOnSuccess); err != nil {
		t.Fatalf("cached-fresh getCreds must succeed, got %v", err)
	}
	if cleared != 1 {
		t.Fatalf("cached-fresh hit must NOT clear (no launch happened), fired=%d", cleared)
	}

	// (3) gated acquire (acquireAllowed=false on expired creds) → NO clear.
	expiredCreds(a)
	if _, err := a.getCreds(false, nil, clearOnSuccess); !errors.Is(err, ErrAcquireDisallowed) {
		t.Fatalf("gated acquire must return ErrAcquireDisallowed, got %v", err)
	}
	if cleared != 1 {
		t.Fatalf("a refused acquire must NOT clear (no successful refresh), fired=%d", cleared)
	}
}

// TestGetCreds_NilClearOnSuccess_NoPanic (P9): nil clearOnSuccess (probe
// path) must be a safe no-op — the success return path guards
// `if clearOnSuccess != nil`.
func TestGetCreds_NilClearOnSuccess_NoPanic(t *testing.T) {
	a := tokenAuth(t)
	expiredCreds(a)
	if _, err := a.getCreds(true, nil, nil); err != nil {
		t.Fatalf("nil clearOnSuccess (probe path) must succeed without panic, got %v", err)
	}
}

// NOTE: TestMaybeRefreshCreds_ClearOnSuccess_FiresAfterSilentRefresh and
// _NilClearOnSuccess_NoPanic were DELETED — maybeRefreshCreds (the fork's native
// 401-refresh) was removed with the roundTripper. The reactive 401 re-resolve is now
// the Scout-side class-aware 401-RT (exec_resolve.go), covered there. The clearOnSuccess
// write-side semantics survive on getCreds (TestGetCreds_ClearOnSuccess_* above) — the
// ONLY refreshCredsLocked caller now, reached eagerly via GetCredsEager.

// TestGetCredsEager_GateRefusesAndClears is a regression lock:
// after the roundTripper-side P7/P7-ext/P9 fields are deleted, the getCreds GATE (the
// KEEP set) must STILL hold when reached via the surviving public GetCredsEager entry
// (NOT the deleted RoundTrip). Proves that mis-deleting the gate would fail here.
func TestGetCredsEager_GateRefusesAndClears(t *testing.T) {
	// (a) !acquireAllowed AND expired creds → ErrAcquireDisallowed (no plugin launch).
	a, launches := gateAuth(t)
	expiredCreds(a)
	if _, err := a.GetCredsEager(false, nil, nil); !errors.Is(err, ErrAcquireDisallowed) {
		t.Fatalf("GetCredsEager(acquireAllowed=false) on expired creds must refuse via the gate (ErrAcquireDisallowed), got %v", err)
	}
	if n := launches.Load(); n != 0 {
		t.Fatalf("the no-acquire gate (reached via GetCredsEager) must NOT launch the plugin, launches=%d", n)
	}

	// (b) cooldownActive()==true → refuses even when acquireAllowed (storm guard).
	b, bLaunches := gateAuth(t)
	expiredCreds(b)
	if _, err := b.GetCredsEager(true, func() bool { return true }, nil); !errors.Is(err, ErrAcquireDisallowed) {
		t.Fatalf("GetCredsEager(acquireAllowed=true)+cooldown active must refuse (ErrAcquireDisallowed), got %v", err)
	}
	if n := bLaunches.Load(); n != 0 {
		t.Fatalf("the cooldown gate (reached via GetCredsEager) must NOT launch the plugin, launches=%d", n)
	}

	// (c) silent-refresh success → clearOnSuccess() fired (cooldown dropped), reached
	// via GetCredsEager (the public eager entry), NOT the deleted RoundTrip.
	c := tokenAuth(t)
	expiredCreds(c)
	cleared := 0
	if _, err := c.GetCredsEager(true, nil, func() { cleared++ }); err != nil {
		t.Fatalf("GetCredsEager acquire-allowed silent refresh must succeed, got %v", err)
	}
	if cleared != 1 {
		t.Fatalf("clearOnSuccess must fire once after a successful eager refresh, fired=%d", cleared)
	}
}

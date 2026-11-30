// exec_test.go — unit tests for the Scout patches to the vendored client-go
// exec authenticator. Covers ONLY the Scout-added surface
// (SetNewCmd setter semantics + the nil-guard launch parity), NOT the upstream
// credential-resolution logic (that is exercised by the execauth + integration
// suites). Package execfork (white-box) so the test can read the unexported
// newCmd field.
package execfork

import (
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/pkg/apis/clientauthentication"
	"k8s.io/client-go/tools/clientcmd/api"
)

// TestSetNewCmd_SetIfNil verifies the setter installs the factory once and is
// idempotent: a second SetNewCmd with a different fn is a no-op (first wins).
func TestSetNewCmd_SetIfNil(t *testing.T) {
	a := &Authenticator{}
	if a.newCmd != nil {
		t.Fatalf("newCmd should start nil")
	}

	first := func(name string, args ...string) *exec.Cmd { return exec.Command("first") }
	second := func(name string, args ...string) *exec.Cmd { return exec.Command("second") }

	a.SetNewCmd(first)
	if a.newCmd == nil {
		t.Fatalf("newCmd must be set after first SetNewCmd")
	}
	// Capture the command produced by the installed factory.
	got := a.newCmd("ignored")
	if got.Args[0] != "first" {
		t.Fatalf("first factory should win, got %q", got.Args[0])
	}

	// Second call must be a no-op (set-if-nil).
	a.SetNewCmd(second)
	got = a.newCmd("ignored")
	if got.Args[0] != "first" {
		t.Fatalf("second SetNewCmd must be a no-op (first wins), got %q", got.Args[0])
	}
}

// TestSetNewCmd_ConcurrentRace runs SetNewCmd from two goroutines on the same
// Authenticator. Under -race this must be clean (the setter takes a.mu) and
// exactly one factory must win. Mirrors the cache-publication hazard: the fork
// publishes the Authenticator before the engine installs the factory, so a
// concurrent reader/writer must be mutex-guarded.
func TestSetNewCmd_ConcurrentRace(t *testing.T) {
	a := &Authenticator{}

	cmdA := func(name string, args ...string) *exec.Cmd { return exec.Command("A") }
	cmdB := func(name string, args ...string) *exec.Cmd { return exec.Command("B") }

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); a.SetNewCmd(cmdA) }()
	go func() { defer wg.Done(); a.SetNewCmd(cmdB) }()
	wg.Wait()

	if a.newCmd == nil {
		t.Fatalf("newCmd must be set after concurrent SetNewCmd")
	}
	// Read under the same mutex the setter uses (avoids a benign read race in
	// the assertion itself); exactly one of A/B won.
	a.mu.Lock()
	produced := a.newCmd("ignored").Args[0]
	a.mu.Unlock()
	if produced != "A" && produced != "B" {
		t.Fatalf("exactly one factory must win, got %q", produced)
	}
}

// TestNewCmd_NilGuardParity verifies that with newCmd==nil the struct retains
// upstream-parity behaviour: the launch-site nil guard falls back to
// exec.Command. We assert the field stays nil (the guard, not the field, is
// what preserves parity) — a full refreshCredsLocked run is covered by the
// execauth/integration suites which exercise real plugins.
func TestNewCmd_NilGuardParity(t *testing.T) {
	a := &Authenticator{}
	if a.newCmd != nil {
		t.Fatalf("a freshly-built Authenticator must have a nil newCmd (upstream-parity launch path)")
	}
}

// testCAData is a minimal valid PEM CA so transport.New can build a TLS RT
// (TLSConfigFor parses the CA pool at build time). Any well-formed CA works —
// the seam never makes a network call in these unit tests.
const testCAData = `-----BEGIN CERTIFICATE-----
MIIBhTCCASugAwIBAgIQIRi6zePL6mKjOipn+dNuaTAKBggqhkjOPQQDAjASMRAw
DgYDVQQKEwdBY21lIENvMB4XDTE3MTAyMDE5NDMwNloXDTE4MTAyMDE5NDMwNlow
EjEQMA4GA1UEChMHQWNtZSBDbzBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IABD0d
7VNhbWvZLWPuj/RtHFjvtJBEwOkhbN/BnnE8rnZR8+sbwnc/KhCk3FhnpHZnQz7B
5aETbbIgmuvewdjvSBSjYzBhMA4GA1UdDwEB/wQEAwICpDATBgNVHSUEDDAKBggr
BgEFBQcDATAPBgNVHRMBAf8EBTADAQH/MCkGA1UdEQQiMCCCDmxvY2FsaG9zdDo1
NDUzgg4xMjcuMC4wLjE6NTQ1MzAKBggqhkjOPQQDAgNIADBFAiEA2zpJEPQyz6/l
Wf86aX6PepsntZv2GYlA5UpabfT2EZICICpJ5h/iI+i341gBmLiAFQOyTDT+/wQc
6MF9+Yw1Yy0t
-----END CERTIFICATE-----`

// NOTE: TestInstallOnRestConfig_BakesTransportAndReDerivesClean,
// _WrapTransportAppliedExactlyOnce, _NilWrapTransport (+ the newSeamTestAuthenticator
// helper) were DELETED — InstallOnRestConfig (the lazy fork-RT seam) no longer exists.
// The eager path injects creds into native rest.Config fields and never bakes a fork
// transport; the contextual-wrap "applied exactly once" property now lives on the
// eager token chain (internal/kubernetes/exec_resolve_test.go
// TestEagerTokenChainsContextual_Unified). The SetNewCmd / onLaunchDone launch-plumbing
// tests below (KEEP set) are unaffected.

// --- onLaunchDone seam --------------------------------------

// newSeamAuthenticatorForCfg builds a real cache-backed *Authenticator for an
// arbitrary plugin cfg so the test can drive refreshCredsLocked directly (white-box).
func newSeamAuthenticatorForCfg(t *testing.T, cfg *api.ExecConfig) *Authenticator {
	t.Helper()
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

// TestSetOnLaunchDone_SetIfNil mirrors TestSetNewCmd_SetIfNil for the new setter:
// the first fn wins and a second SetOnLaunchDone is a no-op (set-if-nil under a.mu).
func TestSetOnLaunchDone_SetIfNil(t *testing.T) {
	a := &Authenticator{}
	if a.onLaunchDone != nil {
		t.Fatalf("onLaunchDone should start nil")
	}
	var firstCalls int
	first := func() { firstCalls++ }
	second := func() { t.Fatalf("second SetOnLaunchDone must be a no-op (first wins)") }

	a.SetOnLaunchDone(first)
	if a.onLaunchDone == nil {
		t.Fatalf("onLaunchDone must be set after first SetOnLaunchDone")
	}
	a.SetOnLaunchDone(second) // set-if-nil → no-op
	a.onLaunchDone()          // calls `first`
	if firstCalls != 1 {
		t.Fatalf("first callback must win and fire once, got %d", firstCalls)
	}
}

// TestSetOnLaunchDone_FiresOnEveryReturn drives refreshCredsLocked on BOTH a
// successful plugin and a failing one; the `defer a.onLaunchDone()` (placed right
// after the newCmd build, before the cmd.Run() body) must fire the callback on
// EVERY return path. If a regression moved the defer after cmd.Run(), the error
// case would not fire it. Runs under -race (callback read/write under a.mu).
func TestSetOnLaunchDone_FiresOnEveryReturn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based plugin tests are POSIX-only")
	}
	tokenScript := `printf '{"kind":"ExecCredential","apiVersion":"client.authentication.k8s.io/v1","status":{"token":"tok-onlaunchdone"}}'`

	// --- success path: plugin prints a valid ExecCredential → success return ---
	{
		cfg := &api.ExecConfig{
			Command:            "sh",
			Args:               []string{"-c", tokenScript},
			APIVersion:         "client.authentication.k8s.io/v1",
			InteractiveMode:    api.NeverExecInteractiveMode,
			ProvideClusterInfo: true,
		}
		a := newSeamAuthenticatorForCfg(t, cfg)
		var calls int32
		a.SetOnLaunchDone(func() { atomic.AddInt32(&calls, 1) })
		a.mu.Lock()
		err := a.refreshCredsLocked() // success → returns past cmd.Run()
		a.mu.Unlock()
		if err != nil {
			t.Fatalf("success-path refreshCredsLocked must succeed, got %v", err)
		}
		if got := atomic.LoadInt32(&calls); got != 1 {
			t.Fatalf("onLaunchDone must fire once on a SUCCESS return, got %d", got)
		}
	}

	// --- error path: plugin exits non-zero → early error return at wrapCmdRunErrorLocked ---
	{
		cfg := &api.ExecConfig{
			Command:            "sh",
			Args:               []string{"-c", "exit 1"},
			APIVersion:         "client.authentication.k8s.io/v1",
			InteractiveMode:    api.NeverExecInteractiveMode,
			ProvideClusterInfo: true,
		}
		a := newSeamAuthenticatorForCfg(t, cfg)
		var calls int32
		a.SetOnLaunchDone(func() { atomic.AddInt32(&calls, 1) })
		a.mu.Lock()
		err := a.refreshCredsLocked() // error → early return, defer still fires
		a.mu.Unlock()
		if err == nil {
			t.Fatalf("error-path refreshCredsLocked must fail (plugin exits non-zero)")
		}
		if got := atomic.LoadInt32(&calls); got != 1 {
			t.Fatalf("onLaunchDone must fire once on an ERROR return, got %d", got)
		}
	}
}

// NOTE: countingWrap (a NewContextualTransport stand-in for the deleted
// InstallOnRestConfig wrap-once test) was removed with that test.

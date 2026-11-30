// exec_resolve_test.go — unit tests for the eager exec-auth resolve path
// (exec_resolve.go). Verifies GetExecRestConfig config-shaping
// (token / cert), the per-cluster single-flight coalescing (N concurrent acquires
// → 1 plugin launch via a launch-counter script), the class-aware Scout 401-RT
// (Silent re-resolves / LikelyInteractive surfaces 401), config-error synchronous
// surfacing, and the intent→gate-flag mapping. POSIX-only (sh-based fake plugin).
// Also covers the 401-retry body-lifetime contract over a REAL http.Transport +
// httptest.Server: the retried response's body must stay readable after RoundTrip
// returns (200 and 401 branches), and a bodied request is replayed via GetBody or not
// retried at all.
// No real cluster — a fake exec-plugin script + an in-memory kubeconfig drive it.
package kubernetes

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const eagerExecAPIV1 = "client.authentication.k8s.io/v1"

// writeExecKubeconfig writes an in-memory kubeconfig whose single context uses an
// exec credential plugin (sh -c <script>), points $KUBECONFIG at it, and returns a
// wired ClusterManager (clusters loaded + execAuthEngine set). POSIX-only.
func writeExecKubeconfig(t *testing.T, ctxName, script string) *ClusterManager {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("sh-based fake exec plugin is POSIX-only")
	}
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[ctxName] = &clientcmdapi.Cluster{
		Server:                   "https://127.0.0.1:1",
		CertificateAuthorityData: []byte("--- fake server CA ---"),
	}
	userName := ctxName + "-user"
	cfg.AuthInfos[userName] = &clientcmdapi.AuthInfo{
		Exec: &clientcmdapi.ExecConfig{
			APIVersion:      eagerExecAPIV1,
			Command:         "sh",
			Args:            []string{"-c", script},
			InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
		},
	}
	cfg.Contexts[ctxName] = &clientcmdapi.Context{Cluster: ctxName, AuthInfo: userName}
	cfg.CurrentContext = ctxName

	path := filepath.Join(t.TempDir(), "kubeconfig-exec")
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))
	t.Setenv("KUBECONFIG", path)

	log, err := logpkg.New(logpkg.DefaultConfig())
	require.NoError(t, err)
	cm, err := NewClusterManager(nil, log)
	require.NoError(t, err)
	cm.execAuthEngine = execauth.NewEngine(
		context.Background(),
		execauth.InteractiveTimeout(),
		execauth.NonInteractiveTimeout(),
		execauth.KillGrace(),
		log,
		// WITHOUT this option the re-mint apparatus is off (zero interval) and the
		// rejection seam is inert — which is exactly what the earlier cases below
		// keep asserting, so it must be ON here or the new cases would pass vacuously.
		// Long enough that no case in this file can accidentally cross it.
		execauth.WithRemintInterval(time.Hour),
	)
	t.Cleanup(cm.execAuthEngine.Shutdown)
	require.Contains(t, cm.clusters, ctxName)
	return cm
}

// tokenPluginScript emits a v1 ExecCredential carrying the given token.
func tokenPluginScript(token string) string {
	return `printf '{"kind":"ExecCredential","apiVersion":"` + eagerExecAPIV1 +
		`","status":{"token":"` + token + `"}}'`
}

// countingTokenScript appends a byte to counterFile on EACH launch (so the test
// can assert how many times the plugin actually ran) and emits a token.
func countingTokenScript(counterFile, token string) string {
	return `printf x >> ` + counterFile + `; ` + tokenPluginScript(token)
}

// certPluginScript emits a v1 ExecCredential carrying a self-signed client
// cert/key pair (cert mode). The credential JSON is written to a temp file and
// the script simply `cat`s it — avoids `printf` escape-processing mangling the PEM
// newlines into invalid JSON.
func certPluginScript(t *testing.T) string {
	t.Helper()
	certPEM, keyPEM := genSelfSignedClientCert(t)
	cred := clientauthCredJSON(certPEM, keyPEM)
	credFile := filepath.Join(t.TempDir(), "cred.json")
	require.NoError(t, os.WriteFile(credFile, []byte(cred), 0o600))
	return "cat " + credFile
}

// clientauthCredJSON builds a v1 ExecCredential JSON with cert/key (PEM newlines
// JSON-escaped to \n).
func clientauthCredJSON(certPEM, keyPEM []byte) string {
	esc := func(b []byte) string {
		out := make([]byte, 0, len(b))
		for _, c := range b {
			if c == '\n' {
				out = append(out, '\\', 'n')
				continue
			}
			out = append(out, c)
		}
		return string(out)
	}
	return `{"kind":"ExecCredential","apiVersion":"` + eagerExecAPIV1 +
		`","status":{"clientCertificateData":"` + esc(certPEM) +
		`","clientKeyData":"` + esc(keyPEM) + `"}}`
}

func genSelfSignedClientCert(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "eager-test-client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM
}

// TestGetExecRestConfig_TokenModeShaping — token mode: TLS intact, WrapTransport
// = Scout injector+401-RT (≠ nil), ExecProvider == nil, NO baked Transport.
func TestGetExecRestConfig_TokenModeShaping(t *testing.T) {
	cm := writeExecKubeconfig(t, "tok-ctx", tokenPluginScript("tok-123"))
	rc, err := cm.GetExecRestConfig(context.Background(), "tok-ctx", ExecIntentUser)
	require.NoError(t, err)
	require.NotNil(t, rc)
	require.Nil(t, rc.ExecProvider, "ExecProvider must be disarmed")
	require.NotNil(t, rc.WrapTransport, "token mode must set the WrapTransport injector")
	require.Nil(t, rc.Transport, "no fork-baked RT on the eager data path")
	require.NotEmpty(t, rc.TLSClientConfig.CAData, "server TLS must stay intact")
	require.Empty(t, rc.TLSClientConfig.CertData, "token mode must NOT set CertData")
}

// TestGetExecRestConfig_CertModeShaping — cert mode: CertData/KeyData populated,
// ExecProvider == nil, no force-SPDY (WrapTransport not the token injector).
func TestGetExecRestConfig_CertModeShaping(t *testing.T) {
	cm := writeExecKubeconfig(t, "cert-ctx", certPluginScript(t))
	rc, err := cm.GetExecRestConfig(context.Background(), "cert-ctx", ExecIntentUser)
	require.NoError(t, err)
	require.Nil(t, rc.ExecProvider)
	require.NotEmpty(t, rc.TLSClientConfig.CertData, "cert mode must populate CertData")
	require.NotEmpty(t, rc.TLSClientConfig.KeyData, "cert mode must populate KeyData")
}

// TestGetExecRestConfig_SingleFlight_NGoroutines_OneLaunch — N concurrent
// USER+BACKGROUND acquires on the SAME cluster collapse to exactly ONE plugin
// launch (key by contextName, NOT InteractiveMode).
func TestGetExecRestConfig_SingleFlight_NGoroutines_OneLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	counter := filepath.Join(t.TempDir(), "launches")
	// A small sleep widens the single-flight window so concurrent callers coalesce.
	script := `sleep 0.2; ` + countingTokenScript(counter, "tok-sf")
	cm := writeExecKubeconfig(t, "sf-ctx", script)

	const n = 8
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		intent := ExecIntentUser
		if i%2 == 0 {
			intent = ExecIntentBackground // mix user + background → still 1 launch
		}
		go func(in ExecIntent) {
			defer wg.Done()
			_, _ = cm.GetExecRestConfig(context.Background(), "sf-ctx", in)
		}(intent)
	}
	wg.Wait()

	data, err := os.ReadFile(counter)
	require.NoError(t, err)
	require.Equal(t, 1, len(data),
		"N concurrent acquires on one cluster must coalesce to exactly ONE launch (got %d)", len(data))
}

// TestGetExecRestConfig_ConfigError_InvalidArgumentSynchronous — a broken exec
// block (unknown apiVersion) surfaces synchronously at build time, NOT as a
// runtime 401.
func TestGetExecRestConfig_ConfigError_InvalidArgumentSynchronous(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	cfg := clientcmdapi.NewConfig()
	const ctxName = "bad-ctx"
	cfg.Clusters[ctxName] = &clientcmdapi.Cluster{Server: "https://127.0.0.1:1"}
	cfg.AuthInfos[ctxName+"-user"] = &clientcmdapi.AuthInfo{
		Exec: &clientcmdapi.ExecConfig{
			APIVersion: "client.authentication.k8s.io/v0-bogus", // rejected by the fork
			Command:    "sh",
			Args:       []string{"-c", tokenPluginScript("x")},
		},
	}
	cfg.Contexts[ctxName] = &clientcmdapi.Context{Cluster: ctxName, AuthInfo: ctxName + "-user"}
	cfg.CurrentContext = ctxName
	path := filepath.Join(t.TempDir(), "kc")
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))
	t.Setenv("KUBECONFIG", path)
	log, _ := logpkg.New(logpkg.DefaultConfig())
	cm, err := NewClusterManager(nil, log)
	require.NoError(t, err)
	cm.execAuthEngine = execauth.NewEngine(context.Background(),
		execauth.InteractiveTimeout(), execauth.NonInteractiveTimeout(), execauth.KillGrace(), log)
	t.Cleanup(cm.execAuthEngine.Shutdown)

	rc, err := cm.GetExecRestConfig(context.Background(), ctxName, ExecIntentUser)
	require.Error(t, err, "a config error must surface synchronously")
	require.Nil(t, rc)
}

// TestGetExecRestConfig_IntentToAcquireAllowedMapping — USER → interactive=true /
// acquireAllowed=true / no-cooldown; BACKGROUND → backgroundAcquireAllowed +
// cooldown overlay. Tests gateForIntent directly.
func TestGetExecRestConfig_IntentToAcquireAllowedMapping(t *testing.T) {
	cm := newBypassTestCM(t)
	silent := silentExecProvider()

	g := cm.gateForIntent("c", silent, ExecIntentUser)
	require.True(t, g.interactive, "USER intent → interactive")
	require.True(t, g.acquireAllowed, "USER intent → acquireAllowed")
	require.False(t, g.gateCooldown, "USER intent → no cooldown gate")

	g = cm.gateForIntent("c", silent, ExecIntentBackground)
	require.False(t, g.interactive, "BACKGROUND intent → not interactive")
	require.True(t, g.acquireAllowed, "BACKGROUND Silent → backgroundAcquireAllowed=true (outside cooldown)")
	require.True(t, g.gateCooldown, "BACKGROUND intent → cooldown overlay")

	// LikelyInteractive on BACKGROUND → acquireAllowed=false (no doomed silent attempt).
	g = cm.gateForIntent("c", interactiveExecProvider(), ExecIntentBackground)
	require.False(t, g.interactive)
	require.False(t, g.acquireAllowed, "BACKGROUND LikelyInteractive → acquireAllowed=false")
	require.True(t, g.gateCooldown)
}

// TestGateForIntent_ClassGateSurvivesClosureRemoval is a regression lock:
// after the per-acquire cooldown closures were removed, the INNER class gate (backgroundAcquireAllowed) must
// STILL refuse a background acquire for a LikelyInteractive cluster — AND for any
// class while in cooldown. If this passes with backgroundAcquireAllowed removed,
// the test is wrong: it must depend on the class gate, not on the deleted closures.
func TestGateForIntent_ClassGateSurvivesClosureRemoval(t *testing.T) {
	cm := newBypassTestCM(t) // carries a real engine (newBypassTestCM)

	// LikelyInteractive BACKGROUND → refused by the surviving class gate; the
	// deleted closure plumbing is no longer referenced anywhere.
	require.False(t, cm.gateForIntent("interactive-cluster", interactiveExecProvider(), ExecIntentBackground).acquireAllowed,
		"class gate still refuses LikelyInteractive background acquire")

	// Silent BACKGROUND, but the cluster is in cooldown → backgroundAcquireAllowed
	// returns false via the engine.InCooldown read (the cooldown gate survives the
	// cutover too; it is now read through the engine, not a per-acquire closure).
	cm.execAuthEngine.ArmCooldownForTest("silent-cooled")
	require.False(t, cm.gateForIntent("silent-cooled", silentExecProvider(), ExecIntentBackground).acquireAllowed,
		"class gate still refuses a Silent acquire while in cooldown")

	// Same Silent cluster, NO cooldown → allowed (the gate is dynamic, not a blanket
	// refusal — confirms the gate still keys on live state post-cutover).
	require.True(t, cm.gateForIntent("silent-fresh", silentExecProvider(), ExecIntentBackground).acquireAllowed,
		"Silent background acquire allowed outside cooldown (post-cutover)")
}

// TestScoutAuth401RT_Interactive_SurfacesNoReResolve — a LikelyInteractive cluster
// 401 is NOT silently re-resolved (would browser); the 401 is surfaced unchanged
// Drives the RT directly with a fake base returning 401.
func TestScoutAuth401RT_Interactive_SurfacesNoReResolve(t *testing.T) {
	cm := newBypassTestCM(t)
	base := &fake401RT{status: http.StatusUnauthorized}
	rt := cm.scoutAuth401RT("c", &execauth.EagerCreds{}, interactiveExecProvider())(base)

	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/api", nil)
	res, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	require.Equal(t, 1, base.calls, "LikelyInteractive 401 must NOT trigger a re-resolve+retry (no second call)")
}

// TestScoutAuth401RT_NonUnauthorized_PassesThrough — a non-401 response is
// returned verbatim with no re-resolve.
func TestScoutAuth401RT_NonUnauthorized_PassesThrough(t *testing.T) {
	cm := newBypassTestCM(t)
	base := &fake401RT{status: http.StatusOK}
	rt := cm.scoutAuth401RT("c", &execauth.EagerCreds{}, silentExecProvider())(base)
	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/api", nil)
	res, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.Equal(t, 1, base.calls)
}

// fake401RT is a base RoundTripper returning a fixed status; counts calls.
type fake401RT struct {
	status int
	calls  int
}

func (f *fake401RT) RoundTrip(req *http.Request) (*http.Response, error) {
	f.calls++
	return &http.Response{
		StatusCode: f.status,
		Body:       http.NoBody,
		Request:    req,
		Header:     make(http.Header),
	}, nil
}

// seq401RT returns the listed statuses in order (one per RoundTrip call), then
// repeats the last. Each response carries a non-empty body so the RT's
// drainAndClose path (exec_resolve.go) is exercised on the 401→retry branch.
type seq401RT struct {
	statuses []int
	calls    int
}

func (s *seq401RT) RoundTrip(req *http.Request) (*http.Response, error) {
	i := s.calls
	if i >= len(s.statuses) {
		i = len(s.statuses) - 1
	}
	s.calls++
	return &http.Response{
		StatusCode: s.statuses[i],
		Body:       io.NopCloser(strings.NewReader(`{"message":"unauthorized"}`)),
		Request:    req,
		Header:     make(http.Header),
	}, nil
}

// liveEagerCreds resolves a real *execauth.EagerCreds through the engine for the
// given sh-runnable token script (so Refresh re-runs the plugin for real). The
// returned creds back the Scout 401-RT's silent re-resolve path. POSIX-only.
func liveEagerCreds(t *testing.T, cm *ClusterManager, ctxName string) *execauth.EagerCreds {
	t.Helper()
	raw, err := cm.rawRestConfigForContext(ctxName, profileTick)
	require.NoError(t, err)
	require.NotNil(t, raw.ExecProvider, "cluster %q must carry an ExecProvider", ctxName)
	cluster, err := buildAuthCluster(raw, raw.ExecProvider)
	require.NoError(t, err)
	eager, err := cm.execAuthEngine.GetCredsEager(
		context.Background(), false, true, ctxName, raw.ExecProvider, cluster,
		execauth.CooldownOpts{}, // the engine builds the cooldown closures internally
	)
	require.NoError(t, err, "initial eager acquire")
	return eager
}

// TestScoutAuth401RT_Silent_ReResolvesAndRetries — AUGMENTED (decision
// test_contracts[0] case "class-aware 401: Silent re-resolves and stays OK").
// A Silent-class cluster that 401s is silently re-resolved by the Scout 401-RT
// (Refresh re-runs the plugin) and the request is retried once → the SECOND
// (retry) round-trip sees 200, so the watch survives WITHOUT NeedsAuth.
// Covers the exec_resolve.go Silent re-resolve→drainAndClose→retry branch.
func TestScoutAuth401RT_Silent_ReResolvesAndRetries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	cm := writeExecKubeconfig(t, "silent-ok", tokenPluginScript("tok-silent"))
	eager := liveEagerCreds(t, cm, "silent-ok")

	base := &seq401RT{statuses: []int{http.StatusUnauthorized, http.StatusOK}}
	// silentExecProvider() classifies Silent → the RT is allowed to re-resolve.
	rt := cm.scoutAuth401RT("silent-ok", eager, silentExecProvider())(base)

	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/api", nil)
	res, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode,
		"Silent 401 must be silently re-resolved + retried → 200 (no NeedsAuth, GAP A)")
	require.Equal(t, 2, base.calls, "exactly one retry after the silent re-resolve")
}

// TestScoutAuth401RT_Silent_401MarksCredentialsRejected: a 401 on a
// Silent cluster must RECORD that the server refused these credentials, so the
// re-resolve below actually re-runs the plugin instead of being handed the same
// token back from cache. Before this the round-tripper called Refresh(true), got
// the cached token, retried with it and collected a second 401 — the cluster then
// sat red until the token's nominal expiry, up to an hour for gcloud.
//
// The plugin here emits a FIXED token, so the observable is the launch count: the
// re-resolve must have asked the plugin a second time. (The retry then still fails
// upstream, which is correct — the session is dead; what is fixed is that Scout
// asks at all.)
//
// ⚠️ MUTATION-VERIFIED. Mutation: delete the r.eager.MarkRejected(sentGen) call in
// exec_resolve.go — no episode opens, getCreds serves the fresh-by-clock cache and
// the plugin is never asked again; the case FAILS on launches == 2.
func TestScoutAuth401RT_Silent_401MarksCredentialsRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	counter := filepath.Join(t.TempDir(), "launches")
	cm := writeExecKubeconfig(t, "silent-mark", countingTokenScript(counter, "tok-fixed"))
	eager := liveEagerCreds(t, cm, "silent-mark") // launch #1

	base := &seq401RT{statuses: []int{http.StatusUnauthorized, http.StatusUnauthorized}}
	rt := cm.scoutAuth401RT("silent-mark", eager, silentExecProvider())(base)

	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/api", nil)
	_, err := rt.RoundTrip(req)
	require.NoError(t, err)

	raw, rerr := os.ReadFile(counter)
	require.NoError(t, rerr)
	require.Len(t, string(raw), 2,
		"the 401 must force a SECOND plugin launch — serving the refused token from cache is the bug")
}

// TestScoutAuth401RT_NonSilent_401DoesNotMark: the rejection seam is
// Silent-only, exactly like the re-resolve it feeds. A LikelyInteractive/Unknown
// plugin would open a browser, so its 401 is surfaced untouched — and nothing may
// be recorded either, or the next background acquire would try to re-mint a class
// we deliberately never re-mint in the background.
//
// ⚠️ MUTATION-VERIFIED, and the first attempt at the mutation taught something.
// Hoisting the MarkRejected call above the isSilent early return does NOT break
// this case: the generation snapshot is class-gated too, so a non-Silent RT passes
// gen 0, the generation check rejects it and nothing is marked. The class gate is
// therefore doubled, and only the COMBINED mutation — take the snapshot
// unconditionally AND hoist the mark — actually marks an interactive cluster. That
// one FAILS this case on the second launch count. Reverted afterwards.
func TestScoutAuth401RT_NonSilent_401DoesNotMark(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	counter := filepath.Join(t.TempDir(), "launches")
	cm := writeExecKubeconfig(t, "interactive-mark", countingTokenScript(counter, "tok-fixed"))
	eager := liveEagerCreds(t, cm, "interactive-mark") // launch #1

	base := &seq401RT{statuses: []int{http.StatusUnauthorized, http.StatusOK}}
	// interactiveExecProvider() classifies non-Silent → no re-resolve, no marking.
	rt := cm.scoutAuth401RT("interactive-mark", eager, interactiveExecProvider())(base)

	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/api", nil)
	res, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, res.StatusCode, "a non-Silent 401 is surfaced unchanged")

	raw, rerr := os.ReadFile(counter)
	require.NoError(t, rerr)
	require.Len(t, string(raw), 1, "a non-Silent 401 must not re-resolve")

	// ⚠️ THE ASSERTION ABOVE IS NOT ENOUGH, and finding that out is why this step
	// exists. Marking on its own launches nothing — the non-Silent branch returns
	// immediately — so a hoisted MarkRejected would leave the launch count at 1 and
	// this case would pass while covering nothing. The mark is only observable
	// through its CONSEQUENCE: a marked Authenticator re-runs the plugin on the next
	// resolve instead of serving the cache.
	_, _ = eager.Refresh(true)
	raw, rerr = os.ReadFile(counter)
	require.NoError(t, rerr)
	require.Len(t, string(raw), 1,
		"nothing may have been marked for a non-Silent class — a later resolve must still be served from cache")
}

// TestScoutAuth401RT_Silent_ReResolveFails_Surfaces401 — AUGMENTED (decision
// test_contracts[0] case "Silent re-resolve failure -> NeedsAuth"). When the
// underlying Silent plugin is dead, the re-resolve fails and the RT surfaces the
// original 401 unchanged (the consumer's MapAuthFailure then maps it to
// errSignInExpired / Unauthenticated). Covers the Refresh-error branch.
func TestScoutAuth401RT_Silent_ReResolveFails_Surfaces401(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	// The plugin succeeds on the FIRST launch (so we get a valid EagerCreds handle
	// with a short-lived token) but exits non-zero on EVERY subsequent launch
	// (marker file). The 401-RT's silent re-resolve then re-runs the now-dead
	// plugin → Refresh fails → the original 401 is surfaced (the dead
	// aws-sso/gcloud-ADC condition).
	marker := filepath.Join(t.TempDir(), "ran-once")
	// expiration in the past forces Refresh to re-launch (no fresh-cache short-circuit).
	deadScript := `if [ -f ` + marker + ` ]; then exit 7; fi; touch ` + marker +
		`; printf '{"kind":"ExecCredential","apiVersion":"` + eagerExecAPIV1 +
		`","status":{"token":"tok-dead","expirationTimestamp":"2000-01-01T00:00:00Z"}}'`
	cm := writeExecKubeconfig(t, "silent-dead", deadScript)
	eager := liveEagerCreds(t, cm, "silent-dead")

	base := &seq401RT{statuses: []int{http.StatusUnauthorized}}
	rt := cm.scoutAuth401RT("silent-dead", eager, silentExecProvider())(base)
	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/api", nil)
	res, err := rt.RoundTrip(req)
	require.NoError(t, err, "the RT surfaces the 401, it does not return a transport error")
	require.Equal(t, http.StatusUnauthorized, res.StatusCode,
		"a failed Silent re-resolve must surface the 401 (→ MapAuthFailure→NeedsAuth)")
	require.Equal(t, 1, base.calls, "no retry when the re-resolve fails")
}

// TestScout401RT_WrappedRoundTripper exercises the WrappedRoundTripper accessors
// (transport.RoundTripperWrapper contract used by client-go CancelRequest /
// transport unwrap). Both the token injector and the 401-RT must expose the base.
func TestScout401RT_WrappedRoundTripper(t *testing.T) {
	cm := newBypassTestCM(t)
	base := &fake401RT{status: http.StatusOK}

	injRT := cm.tokenInjector("c", &execauth.EagerCreds{}, false)(base)
	require.Equal(t, base, injRT.(*execTokenInjector).WrappedRoundTripper())

	scoutRT := cm.scoutAuth401RT("c", &execauth.EagerCreds{}, silentExecProvider())(base)
	require.Equal(t, base, scoutRT.(*execScout401RT).WrappedRoundTripper())
}

// TestExecTokenInjector_InjectsBearer — AUGMENTED (coverage of the unified
// token-mode chain's injection layer). On a request with NO Authorization header the
// injector reads the live cached token via EagerCreds.Refresh and stamps
// `Authorization: Bearer <token>` on a CLONE of the request (never mutating the
// caller's shared *http.Request). Covers exec_resolve.go execTokenInjector.RoundTrip
// happy path (the per-request Bearer read that replaced the fork-baked token-wrap).
func TestExecTokenInjector_InjectsBearer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	cm := writeExecKubeconfig(t, "inj-ok", tokenPluginScript("tok-inject"))
	eager := liveEagerCreds(t, cm, "inj-ok")

	base := &authCapturingRT{status: http.StatusOK}
	rt := cm.tokenInjector("inj-ok", eager, true)(base)

	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/api", nil)
	res, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.Equal(t, "Bearer tok-inject", base.seenAuth,
		"injector must stamp the live cached token as a Bearer header")
	require.Empty(t, req.Header.Get("Authorization"),
		"injector must clone the request, NOT mutate the caller's shared *http.Request")
}

// TestExecTokenInjector_PreservesExistingAuthorization — AUGMENTED. A request that
// already carries an Authorization header (e.g. kubectl --token) is passed through
// UNTOUCHED: the injector must not overwrite a caller-set credential (mirrors the
// retired fork roundTripper precedence). Covers the early-return precedence branch.
func TestExecTokenInjector_PreservesExistingAuthorization(t *testing.T) {
	cm := newBypassTestCM(t)
	base := &authCapturingRT{status: http.StatusOK}
	// A non-nil EagerCreds whose Refresh is never reached (early return on the
	// pre-set header), so a bare struct is sufficient here.
	rt := cm.tokenInjector("c", &execauth.EagerCreds{}, true)(base)

	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/api", nil)
	req.Header.Set("Authorization", "Bearer caller-supplied")
	_, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, "Bearer caller-supplied", base.seenAuth,
		"a caller-set Authorization header must be left untouched (precedence)")
}

// authCapturingRT records the Authorization header it saw, then returns a fixed status.
type authCapturingRT struct {
	status   int
	seenAuth string
}

func (a *authCapturingRT) RoundTrip(req *http.Request) (*http.Response, error) {
	a.seenAuth = req.Header.Get("Authorization")
	return &http.Response{
		StatusCode: a.status,
		Body:       http.NoBody,
		Request:    req,
		Header:     make(http.Header),
	}, nil
}

// ===== probe gate / unified contextual chain / impersonate-once =====

// TestGateForIntent_Probe — the ExecIntentProbe arm maps to
// (interactive forceNever-for-Silent, acquireAllowed=true, respectCooldown=false).
func TestGateForIntent_Probe(t *testing.T) {
	cm := newBypassTestCM(t)

	// Silent class → probeExecInteractive returns interactive=false (forceNever) →
	// no background browser; but acquire is allowed and there is NO cooldown gate.
	g := cm.gateForIntent("ctx-silent", silentExecProvider(), ExecIntentProbe)
	require.False(t, g.interactive, "probe forces Never (interactive=false) for Silent classes (no background browser)")
	require.True(t, g.acquireAllowed, "probe must be acquire-allowed (a re-auth click)")
	require.False(t, g.gateCooldown, "probe must NOT be cooldown-gated (lockout)")

	// LikelyInteractive class → interactive=true (the click MAY open a browser),
	// still acquire-allowed + no cooldown gate.
	g = cm.gateForIntent("ctx-interactive", interactiveExecProvider(), ExecIntentProbe)
	require.True(t, g.interactive, "probe keeps interactive=true for LikelyInteractive (re-auth click)")
	require.True(t, g.acquireAllowed)
	require.False(t, g.gateCooldown)

	// Unknown class is ALSO interactive on probe (execRequiresInteractiveAcquire is
	// true for Unknown) — must NOT be excluded (the ClassifyExecPlugin!=Silent bug).
	require.True(t, cm.gateForIntent("ctx-unknown", unknownExecProvider(), ExecIntentProbe).interactive,
		"probe keeps interactive=true for Unknown (not excluded; nebius lesson)")
}

// TestEagerTokenChainsContextual_Unified — the eager token-mode
// WrapTransport composes the per-cluster contextual wrap as the OUTERMOST layer,
// chained UNDER the tokenInjector/scoutAuth401RT (not overwritten). Asserted for a
// token-mode eager build (the same shared path serves long-lived AND data-plane); cert
// mode preserves the wrap by not touching WrapTransport.
func TestEagerTokenChainsContextual_Unified(t *testing.T) {
	cm := writeExecKubeconfig(t, "chain-ctx", tokenPluginScript("tok-chain"))
	rc, err := cm.GetExecRestConfig(context.Background(), "chain-ctx", ExecIntentBackground)
	require.NoError(t, err)
	require.NotNil(t, rc.WrapTransport, "token mode must set WrapTransport")

	// Apply the composed chain to a sentinel base. transport.Wrappers applies the
	// FIRST wrapper innermost; the contextual wrap is placed LAST → it is the
	// OUTERMOST returned RoundTripper.
	base := &fake401RT{status: http.StatusOK}
	composed := rc.WrapTransport(base)
	ct, ok := composed.(*contextualTransport)
	require.True(t, ok, "the contextual wrap must be the OUTERMOST layer of the eager token chain (not overwritten by tokenInjector/scoutAuth401RT)")
	require.Equal(t, "chain-ctx", ct.clusterID, "contextual wrap must carry the per-cluster id")

	// Cert mode preserves the contextual wrap by NOT touching WrapTransport: it is
	// the wrap rawRestConfigForContext set (a func returning *contextualTransport).
	certCM := writeExecKubeconfig(t, "cert-chain", certPluginScript(t))
	certRC, err := certCM.GetExecRestConfig(context.Background(), "cert-chain", ExecIntentBackground)
	require.NoError(t, err)
	require.NotNil(t, certRC.WrapTransport, "cert mode must leave the raw contextual WrapTransport intact")
	certComposed := certRC.WrapTransport(base)
	_, certOK := certComposed.(*contextualTransport)
	require.True(t, certOK, "cert mode keeps the contextual wrap (untouched WrapTransport)")
}

// TestGetExecRestConfigStampsImpersonationOnce — reaching GetExecRestConfig
// via the GetCallerRestConfig wrapper applies the caller credential EXACTLY once
// (the wrapper does not apply it again on top of the eager path). With no
// identity in the unit harness the credential is not asked — so the observable
// contract is that the wrapper-reached config is shaped identically to the direct eager
// build (no double-stamp / no divergent Impersonate fields).
func TestGetExecRestConfigStampsImpersonationOnce(t *testing.T) {
	cm := writeExecKubeconfig(t, "imp-ctx", tokenPluginScript("tok-imp"))

	viaWrapper, err := cm.GetCallerRestConfig(context.Background(), "imp-ctx")
	require.NoError(t, err)
	require.NotNil(t, viaWrapper)

	// The wrapper routes through the eager path, whose final copy+act step
	// applies the caller credential. No identity → Impersonate stays empty
	// (applied once, not twice — a double application would still be empty here,
	// but the wrapper must NOT apply it a SECOND time; the direct eager build is
	// the reference shape).
	direct, err := cm.GetExecRestConfig(context.Background(), "imp-ctx", ExecIntentBackground)
	require.NoError(t, err)
	require.Equal(t, direct.Impersonate.UserName, viaWrapper.Impersonate.UserName,
		"wrapper-reached config must carry the SAME impersonation as the direct eager build (stamped once)")
	require.Equal(t, direct.Impersonate.Groups, viaWrapper.Impersonate.Groups,
		"no extra impersonation groups from a double-stamp")
	require.Nil(t, viaWrapper.ExecProvider, "eager path disarms ExecProvider")
}

// exec401BodyServer is an httptest handler that answers 401 for its first
// `unauthorizedAttempts` requests and then answers `finalStatus`/`finalBody`. It records
// the exact body bytes observed on EVERY attempt so a replay test can compare them.
//
// The recording is mutex-guarded: the handler runs on the server's goroutine while the
// test reads from its own, and a slice must not be guarded with an ad-hoc
// atomic flag. Every 401 carries a non-empty body so the drain/refuse paths are real.
//
// The withheld-body attempt is the load-bearing part of this fixture. On that attempt the
// handler pushes the status line and headers onto the wire and then BLOCKS until the test
// releases it, so the response body is still IN FLIGHT when RoundTrip returns. Without
// that, net/http has the whole small response sitting in the connection reader before
// RoundTrip returns, the caller's read never touches the wire, and a cancelled request
// context is unobservable — the test then passes on the BUGGY code too. That was measured,
// not reasoned: see the negative acceptance criterion below.
type exec401BodyServer struct {
	mu                   sync.Mutex
	bodies               [][]byte
	unauthorizedAttempts int
	holdBodyOnAttempt    int
	finalStatus          int
	finalBody            string
	releaseBody          chan struct{}
	releaseOnce          sync.Once
}

const exec401ServerBody = `{"kind":"Status","code":401,"message":"Unauthorized"}`

// newExec401BodyServer builds the recorder. holdOnAttempt is the 1-based attempt whose
// body is withheld until the test releases it (0 = never withhold).
//
// The t.Cleanup release registered below is a LAST-RESORT net, NOT protection for
// srv.Close: Go runs a test's own `defer`s BEFORE its t.Cleanup callbacks, so a
// `defer srv.Close()` that is already blocked on a withheld handler never reaches the
// cleanup — httptest.Server.Close waits for outstanding requests, and the whole PACKAGE
// then dies on the go-test timeout instead of reporting the assertion that actually
// failed (measured, not reasoned: it reproduced `panic: test timed out` +
// "httptest.Server blocked in Close" from a single failing require).
//
// So a test that withholds a body MUST ALSO `defer rec.releaseAll()` AFTER its
// `defer srv.Close()` — defers are LIFO, so the release runs first and Close finds no
// wedged handler. Both withholding tests below do exactly that.
func newExec401BodyServer(t *testing.T, unauthorizedAttempts, holdOnAttempt, finalStatus int, finalBody string) *exec401BodyServer {
	t.Helper()
	s := &exec401BodyServer{
		unauthorizedAttempts: unauthorizedAttempts,
		holdBodyOnAttempt:    holdOnAttempt,
		finalStatus:          finalStatus,
		finalBody:            finalBody,
		releaseBody:          make(chan struct{}),
	}
	t.Cleanup(s.releaseAll)
	return s
}

// releaseAll unblocks a withheld body. Idempotent, so a test may call it explicitly after
// RoundTrip returns and still leave the t.Cleanup safety net armed.
func (s *exec401BodyServer) releaseAll() {
	s.releaseOnce.Do(func() { close(s.releaseBody) })
}

func (s *exec401BodyServer) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.bodies = append(s.bodies, b)
	attempt := len(s.bodies)
	s.mu.Unlock()

	status, payload := s.finalStatus, s.finalBody
	if attempt <= s.unauthorizedAttempts {
		status, payload = http.StatusUnauthorized, exec401ServerBody
	}
	w.WriteHeader(status)
	if attempt == s.holdBodyOnAttempt {
		w.(http.Flusher).Flush()
		<-s.releaseBody
	}
	_, _ = w.Write([]byte(payload))
}

// observed returns a copy of the per-attempt body recording.
func (s *exec401BodyServer) observed() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]byte, len(s.bodies))
	copy(out, s.bodies)
	return out
}

// realTransport401RT wires the Scout 401-RT over a REAL *http.Transport. A fake
// RoundTripper handing back a context-free body cannot reproduce the retry-context bug — the bug
// is that the retry ran on a derived context whose cancel fired when RoundTrip returned,
// and only a real transport ties a response body to that context. This is exactly why
// the fake-RT tests above stayed green on the buggy code.
func realTransport401RT(t *testing.T, ctxName, token string) http.RoundTripper {
	t.Helper()
	cm := writeExecKubeconfig(t, ctxName, tokenPluginScript(token))
	eager := liveEagerCreds(t, cm, ctxName)
	tr := &http.Transport{}
	t.Cleanup(tr.CloseIdleConnections)
	return cm.scoutAuth401RT(ctxName, eager, silentExecProvider())(tr)
}

// TestScoutAuth401RT_RetriedBody_ReadableAfterRoundTripReturns_200 pins the body lifetime
// on the retry-200 branch: the server 401s once, the Silent re-resolve succeeds, the
// retry gets 200 — and the caller can still read the body AFTER RoundTrip returned.
// Before the fix this read failed with "context canceled" (the derived retry context died at
// return).
func TestScoutAuth401RT_RetriedBody_ReadableAfterRoundTripReturns_200(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	const okBody = `{"major":"1","minor":"30"}`
	rec := newExec401BodyServer(t, 1, 2, http.StatusOK, okBody)
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()
	// LIFO: this runs BEFORE srv.Close, so a failing assertion below cannot leave the
	// withheld handler wedged and hang Close (see newExec401BodyServer).
	defer rec.releaseAll()

	rt := realTransport401RT(t, "silent-body-200", "tok-body-200")
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/version", nil)
	require.NoError(t, err)

	res, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode, "401 → silent re-resolve → retry → 200")
	require.Len(t, rec.observed(), 2, "exactly one retry after the silent re-resolve")

	// RoundTrip has returned; only NOW may the retried body reach the wire.
	rec.releaseAll()

	body, readErr := io.ReadAll(res.Body)
	require.NoError(t, readErr,
		"retried 200 body MUST stay readable after RoundTrip returns")
	require.NoError(t, res.Body.Close())
	require.Equal(t, okBody, string(body), "the retried body must arrive intact, not truncated")
}

// TestScoutAuth401RT_RetriedBody_ReadableAfterRoundTripReturns_401 pins the body lifetime
// on the retry-401 branch: the re-resolve succeeds but the server rejects the fresh
// token too, so the SECOND 401 is surfaced. Its body must also outlive RoundTrip — the
// branch a lifetime bug hides in longest, since callers often ignore an error body.
func TestScoutAuth401RT_RetriedBody_ReadableAfterRoundTripReturns_401(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	rec := newExec401BodyServer(t, 2, 2, http.StatusOK, "")
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()
	// LIFO: this runs BEFORE srv.Close, so a failing assertion below cannot leave the
	// withheld handler wedged and hang Close (see newExec401BodyServer).
	defer rec.releaseAll()

	rt := realTransport401RT(t, "silent-body-401", "tok-body-401")
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/version", nil)
	require.NoError(t, err)

	res, err := rt.RoundTrip(req)
	require.NoError(t, err, "the RT surfaces the 401, it does not return a transport error")
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	require.Len(t, rec.observed(), 2, "one retry, then the second 401 is surfaced")

	// RoundTrip has returned; only NOW may the surfaced 401 body reach the wire.
	rec.releaseAll()

	body, readErr := io.ReadAll(res.Body)
	require.NoError(t, readErr,
		"retried 401 body MUST stay readable after RoundTrip returns")
	require.NoError(t, res.Body.Close())
	require.Equal(t, exec401ServerBody, string(body))
}

// TestScoutAuth401RT_BodiedRequest_ReplaysViaGetBody pins the OUTCOME for a
// rewindable bodied request: the retry carries the FULL body, never an empty one, so an
// eviction/apply is not silently truncated. Asserts the server saw identical bytes twice.
//
// Adequacy, stated honestly (measured on Go 1.25, not reasoned): this test also passes
// against the older code. net/http's own rewind machinery re-reads a request whose rewind
// hook is populated once the shared body has been consumed, so the OBSERVABLE outcome is
// the same with or without Scout's explicit rewind. It is therefore a behaviour contract,
// not a mutation proof of that block — the proof lives in _RewindFails_RefusesRetry
// below, whose fixture net/http cannot rescue. Keeping both is deliberate: this one pins
// what the API server must receive, that one pins who guarantees it.
func TestScoutAuth401RT_BodiedRequest_ReplaysViaGetBody(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	const payload = `{"kind":"Eviction","apiVersion":"policy/v1","metadata":{"name":"pod-a"}}`
	rec := newExec401BodyServer(t, 1, 0, http.StatusCreated, "")
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()

	rt := realTransport401RT(t, "silent-body-replay", "tok-replay")
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/eviction", strings.NewReader(payload))
	require.NoError(t, err)
	require.NotNil(t, req.GetBody,
		"precondition: a *strings.Reader body makes net/http populate GetBody")

	res, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, res.StatusCode)
	drainAndClose(res)

	seen := rec.observed()
	require.Len(t, seen, 2, "the bodied request must be retried exactly once")
	require.Equal(t, payload, string(seen[0]), "attempt 1 must carry the full body")
	require.Equal(t, payload, string(seen[1]),
		"attempt 2 must carry the SAME full body, never an empty one")
}

// TestScoutAuth401RT_BodiedRequest_NoGetBody_RefusesRetry pins the other half of the bodied-request rule:
// a bodied request with no rewind hook must NOT be retried (it would go out empty).
// Exactly one round-trip happens, the 401 is surfaced, and its body is still READABLE —
// that last assertion is what proves the refuse branch sits ABOVE drainAndClose, which
// would otherwise have consumed and closed it.
func TestScoutAuth401RT_BodiedRequest_NoGetBody_RefusesRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	const payload = `{"kind":"Eviction","apiVersion":"policy/v1","metadata":{"name":"pod-b"}}`
	rec := newExec401BodyServer(t, 1, 0, http.StatusCreated, "")
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()

	rt := realTransport401RT(t, "silent-body-norewind", "tok-norewind")
	// io.NopCloser hides the *strings.Reader, so net/http cannot snapshot it and leaves
	// GetBody nil (request.go default branch) — the non-rewindable shape.
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/eviction",
		io.NopCloser(strings.NewReader(payload)))
	require.NoError(t, err)
	require.NotNil(t, req.Body, "precondition: the request is bodied")
	require.Nil(t, req.GetBody, "precondition: a generic io.Reader body leaves GetBody nil")

	res, err := rt.RoundTrip(req)
	require.NoError(t, err, "the RT surfaces the 401, it does not return a transport error")
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	require.Len(t, rec.observed(), 1, "a non-rewindable bodied request must NOT be retried")

	body, readErr := io.ReadAll(res.Body)
	require.NoError(t, readErr, "the surfaced 401 body must not be drained by the refuse path")
	require.NoError(t, res.Body.Close())
	require.Equal(t, exec401ServerBody, string(body),
		"body intact proves the refuse branch precedes drainAndClose")
}

// TestScoutAuth401RT_BodiedRequest_RewindFails_RefusesRetry pins the third branch —
// the rewind hook is present but ERRORS — and it is the MUTATION PROOF for the explicit
// rewind block: the RT must refuse the retry and surface the first 401 with its body
// intact, exactly one round-trip having reached the server.
//
// Delete that block from execScout401RT.RoundTrip and this test fails. Measured, not
// argued: net/http then sends the retry with the drained body, its own rewind machinery
// calls the same failing hook, and RoundTrip returns a transport error with a NIL
// response instead of the 401. That is the discrimination the sibling replay test cannot
// make, because net/http's rewind produces the same observable outcome there.
func TestScoutAuth401RT_BodiedRequest_RewindFails_RefusesRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	const payload = `{"kind":"Eviction","apiVersion":"policy/v1","metadata":{"name":"pod-c"}}`
	rec := newExec401BodyServer(t, 1, 0, http.StatusCreated, "")
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()

	rt := realTransport401RT(t, "silent-body-rewindfail", "tok-rewindfail")
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/eviction", strings.NewReader(payload))
	require.NoError(t, err)
	require.NotNil(t, req.Body, "precondition: the request is bodied")
	// A rewind hook that always fails. io.ErrUnexpectedEOF stands in for a real reader
	// fault; the value is irrelevant, only that the hook returns an error.
	req.GetBody = func() (io.ReadCloser, error) { return nil, io.ErrUnexpectedEOF }

	res, err := rt.RoundTrip(req)
	require.NoError(t, err,
		"a failed rewind must surface the 401, not a transport error with a nil response")
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	require.Len(t, rec.observed(), 1, "a request whose rewind hook fails must NOT be retried")

	body, readErr := io.ReadAll(res.Body)
	require.NoError(t, readErr, "the surfaced 401 body must not be drained by the refuse path")
	require.NoError(t, res.Body.Close())
	require.Equal(t, exec401ServerBody, string(body))
}

// ctxCapture401RT is a base RoundTripper that records the CONTEXT of every attempt and
// answers with the listed statuses in order (repeating the last). Its responses carry a
// non-empty body so the 401→retry branch still runs drainAndClose.
type ctxCapture401RT struct {
	statuses []int
	ctxs     []context.Context
}

func (c *ctxCapture401RT) RoundTrip(req *http.Request) (*http.Response, error) {
	i := len(c.ctxs)
	if i >= len(c.statuses) {
		i = len(c.statuses) - 1
	}
	c.ctxs = append(c.ctxs, req.Context())
	return &http.Response{
		StatusCode: c.statuses[i],
		Body:       io.NopCloser(strings.NewReader(`{"message":"unauthorized"}`)),
		Request:    req,
		Header:     make(http.Header),
	}, nil
}

// TestScoutAuth401RT_RetryUsesCallerContextVerbatim pins the retry-context bug at its CAUSE
// rather than at one of its symptoms: the retry must run on the caller's OWN context,
// with no derived cancel and no deadline of Scout's own.
//
// Why the sibling body-lifetime tests are not enough (this is the gap this test closes).
// They observe a body being readable a few milliseconds after RoundTrip returns, so they
// die on the ORIGINAL bug — `context.WithTimeout` + `defer cancel()`, which cancels at
// return — but they would stay green under any re-introduced budget whose duration
// simply outlives the test. That is not a hypothetical shape: it is exactly the retry
// budget that was deleted (env-sourced, 30s by default), which no unit test would ever
// notice — the knob's name is deliberately NOT spelled here.
// In production this RT also wraps SPDY exec/port-forward and long-lived watches,
// where any live deadline over a retried response silently kills the session at N
// seconds. Asserting on the context ITSELF is deadline-value-independent.
//
// Both subtests fail on the old shape: the retry context is a different value, and
// carries a deadline the caller never asked for (measured against a re-introduced
// derived context, not reasoned).
func TestScoutAuth401RT_RetryUsesCallerContextVerbatim(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only")
	}
	cm := writeExecKubeconfig(t, "silent-ctx", tokenPluginScript("tok-ctx"))
	eager := liveEagerCreds(t, cm, "silent-ctx")

	newRT := func(base http.RoundTripper) http.RoundTripper {
		return cm.scoutAuth401RT("silent-ctx", eager, silentExecProvider())(base)
	}

	t.Run("deadline-free caller: the retry stays deadline-free", func(t *testing.T) {
		base := &ctxCapture401RT{statuses: []int{http.StatusUnauthorized, http.StatusOK}}
		ctx := context.Background()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.invalid/api", nil)
		require.NoError(t, err)

		res, err := newRT(base).RoundTrip(req)
		require.NoError(t, err)
		drainAndClose(res)
		require.Len(t, base.ctxs, 2, "precondition: the silent re-resolve retried once")

		require.Equal(t, base.ctxs[0], base.ctxs[1],
			"the retry must reuse the caller's context VALUE, not a derived child")
		_, hasDeadline := base.ctxs[1].Deadline()
		require.False(t, hasDeadline,
			"Scout must not impose a deadline the caller never set — a watch/SPDY session dies at it")
		require.NoError(t, base.ctxs[1].Err(),
			"the retry context must still be live after RoundTrip returns, so the body stays readable")
	})

	t.Run("deadlined caller: the caller's deadline is inherited unshortened", func(t *testing.T) {
		base := &ctxCapture401RT{statuses: []int{http.StatusUnauthorized, http.StatusOK}}
		// Far enough out that ANY plausible Scout-side budget would shorten it, and long
		// enough that the assertion cannot flake on a slow machine.
		want := time.Now().Add(2 * time.Hour)
		ctx, cancel := context.WithDeadline(context.Background(), want)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.invalid/api", nil)
		require.NoError(t, err)

		res, err := newRT(base).RoundTrip(req)
		require.NoError(t, err)
		drainAndClose(res)
		require.Len(t, base.ctxs, 2, "precondition: the silent re-resolve retried once")

		got, hasDeadline := base.ctxs[1].Deadline()
		require.True(t, hasDeadline, "the caller's own deadline must survive the retry")
		require.WithinDuration(t, want, got, time.Second,
			"the retry must inherit the CALLER's deadline verbatim, never a Scout-imposed shorter one")
		require.NoError(t, base.ctxs[1].Err(), "still live after RoundTrip returns")
	})
}

// TestCooldownTTLForClass_OnlySilentGetsATTL is the positive-whitelist rule as a pure
// function, and it is the anti-storm guard of the whole feature.
//
// The TTL must be granted by a POSITIVE `== Silent` whitelist. The tempting shape is
// the negation used one file over in backgroundAcquireAllowed — `!= LikelyInteractive`
// — and it is WRONG here: class Unknown covers nebius, tsh, oidc-login and pinniped
// (all Unknown), Unknown is already permitted to launch in the background,
// and the cooldown is its ONLY brake. A negation-shaped exemption hands Unknown a
// finite TTL and returns the browser-popup storm at TTL cadence.
//
// ⚠️ MUTATION REQUIRED. Mutation: replace `== Silent` in
// cooldownTTLForClass with `!= LikelyInteractive`. The Unknown row below then gets a
// non-zero TTL and this case FAILS. Revert afterwards. A run of this suite that has not
// exercised that mutation has not verified this rule.
func TestCooldownTTLForClass_OnlySilentGetsATTL(t *testing.T) {
	cm := newBypassTestCM(t)

	cases := []struct {
		name    string
		exec    *clientcmdapi.ExecConfig
		wantTTL bool // true = the configured TTL, false = 0 (the FOREVER gate)
	}{
		{"Silent (gke-gcloud-auth-plugin)", silentExecProvider(), true},
		{"LikelyInteractive", interactiveExecProvider(), false},
		{"Unknown (nebius/tsh/oidc-login/pinniped)", unknownExecProvider(), false},
		{"nil exec — ClassifyExecPlugin(nil) is Silent, so the nil guard carries this row", nil, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cm.cooldownTTLForClass(tc.exec)
			if tc.wantTTL {
				if got <= 0 {
					t.Fatalf("Silent must receive a finite TTL, got %v", got)
				}
				return
			}
			if got != 0 {
				t.Fatalf("only Silent may receive a TTL; this class got %v — the exemption "+
					"has been written as a negation and class Unknown can now storm at TTL cadence", got)
			}
		})
	}
}

// TestGateForIntent_ForcedPassKeepsTheLaunchCap pins two rules together, because
// they are one mistake made two ways.
//
// respectCooldown must stay TRUE: GetCredsEager arms the priority bypass on
// `reqInteractive || !respectCooldown`, so expressing the forced pass as
// respectCooldown=false would let every cluster in a 58-wide pass skip the
// concurrent-launch cap at once — the exact storm the cap exists for. The gate is
// opened instead by gateCooldown=false, which touches nothing else.
//
// interactive must stay FALSE: reusing ExecIntentProbe would route through
// probeExecInteractive, which returns interactive=true for every non-Silent class —
// a batch of browsers across the kubeconfig.
func TestGateForIntent_ForcedPassKeepsTheLaunchCap(t *testing.T) {
	cm := newBypassTestCM(t)

	g := cm.gateForIntent("forced-ctx", silentExecProvider(), ExecIntentForcedPass)

	if !g.respectCooldown {
		t.Fatalf("respectCooldown must stay TRUE — a false here arms the priority " +
			"bypass for every cluster in the pass")
	}
	if g.gateCooldown {
		t.Fatalf("gateCooldown must be FALSE — the forced pass exists to reach clusters " +
			"the gate would refuse")
	}
	if g.interactive {
		t.Fatalf("the forced pass must never be interactive (it is not ExecIntentProbe)")
	}
	if !g.acquireAllowed {
		t.Fatalf("a Silent cluster must be acquire-allowed on the forced pass")
	}

	// Class-aware even here: LikelyInteractive stays out, so a forced pass over a large
	// kubeconfig cannot open a browser per cluster.
	gi := cm.gateForIntent("forced-interactive-ctx", interactiveExecProvider(), ExecIntentForcedPass)
	if gi.acquireAllowed {
		t.Fatalf("LikelyInteractive must NOT be acquire-allowed on the forced pass")
	}

	// Unknown IS admitted at the intent layer, and that is deliberate — pin it so it
	// stays a decision rather than an accident. Two things ride
	// on this row:
	//
	//  1. ROUTE REACH. Every route that uses this intent goes through the bucket sort,
	//     whose arm 3 (clusterRequiresInteractiveAuth, true for LikelyInteractive AND
	//     Unknown) filters Unknown out before arm 4 — TriggerSingleValidation too.
	//     So no route reaches a launch of Unknown today; the routing is the
	//     guard, pinned by TestTriggerSingleValidation_UnknownCooldown_neverResolves.
	//  2. THE DUPLICATED PREDICATE. This arm repeats backgroundAcquireAllowed's
	//     `!= LikelyInteractive` instead of sharing a helper, because extracting one
	//     would mean editing cluster_auth_detect.go (do-not-touch). A one-off
	//     check for divergence never runs again —
	//     so it is these two rows, on the class the two predicates could silently
	//     disagree about, that survive the merge as the actual guard.
	gu := cm.gateForIntent("forced-unknown-ctx", unknownExecProvider(), ExecIntentForcedPass)
	if !gu.acquireAllowed {
		t.Fatalf("Unknown must be acquire-allowed on the forced pass — the intent layer " +
			"agrees with backgroundAcquireAllowed about Unknown (see the counterpart below)")
	}
	if gu.interactive {
		t.Fatalf("Unknown must still be non-interactive on the forced pass")
	}
	// The counterpart half: the do-not-touch predicate must agree about Unknown on the
	// BACKGROUND intent, with no cooldown armed. If someone narrows
	// cluster_auth_detect.go to `== Silent`, this is what goes red.
	if !cm.gateForIntent("bg-unknown-ctx", unknownExecProvider(), ExecIntentBackground).acquireAllowed {
		t.Fatalf("backgroundAcquireAllowed and the forced-pass arm have DIVERGED on class " +
			"Unknown — the two predicates are duplicated by design and must stay in step")
	}

	// And the cooldown does not suppress it: an armed gate is what it is for.
	cm.execAuthEngine.ArmCooldownForTest("forced-cooled")
	gc := cm.gateForIntent("forced-cooled", silentExecProvider(), ExecIntentForcedPass)
	if !gc.acquireAllowed {
		t.Fatalf("an armed cooldown must NOT refuse the forced pass — that is the whole point")
	}
}

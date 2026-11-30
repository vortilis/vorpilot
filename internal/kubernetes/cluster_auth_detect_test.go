// cluster_auth_detect_test.go — unit tests for exec-auth detection helpers
// Both clusterRequiresInteractiveAuth and initialStatusForCluster are methods on
// *ClusterManager (so they can consult the per-CM memo + appConfig). Tests
// construct a synthetic ClusterManager via newTestCM() and invoke the
// methods directly.
//
// Env-isolation: SCOUT_DEFER_EXEC_AUTH_PROBE is explicitly unset via
// os.Unsetenv + t.Cleanup (per Pass-2 review feedback: do NOT mix
// t.Setenv("X","") with os.Unsetenv).
package kubernetes

import (
	"context"
	"os"
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// newTestCM constructs a minimal ClusterManager suitable for the auth-detect
// unit tests. Logger is real (DefaultConfig); appConfig is left for the caller
// to set explicitly when the test needs it.
func newTestCM(t *testing.T) *ClusterManager {
	t.Helper()
	lg, err := logpkg.New(logpkg.DefaultConfig())
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	return &ClusterManager{logger: lg}
}

// buildKubeconfigWithExec returns a kubeconfig with one exec-auth user. The
// exec block defaults to kubelogin --login=interactive (LikelyInteractive)
// so the legacy "exec present → interactive" expectation continues to hold.
func buildKubeconfigWithExec(ctxName, userName string) *clientcmdapi.Config {
	return &clientcmdapi.Config{
		Contexts: map[string]*clientcmdapi.Context{
			ctxName: {AuthInfo: userName, Cluster: "cluster1"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			userName: {
				Exec: &clientcmdapi.ExecConfig{
					Command:    "kubelogin",
					Args:       []string{"--login=interactive"},
					APIVersion: "client.authentication.k8s.io/v1",
				},
			},
		},
	}
}

// buildKubeconfigWithToken returns a kubeconfig with one token-only user (no exec).
func buildKubeconfigWithToken(ctxName, userName string) *clientcmdapi.Config {
	return &clientcmdapi.Config{
		Contexts: map[string]*clientcmdapi.Context{
			ctxName: {AuthInfo: userName, Cluster: "cluster1"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			userName: {
				Token: "tok-1234",
			},
		},
	}
}

// buildKubeconfigWithAuthProvider returns a kubeconfig with legacy auth-provider
// (oidc) — must NOT be treated as interactive (out of scope).
func buildKubeconfigWithAuthProvider(ctxName, userName string) *clientcmdapi.Config {
	return &clientcmdapi.Config{
		Contexts: map[string]*clientcmdapi.Context{
			ctxName: {AuthInfo: userName, Cluster: "cluster1"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			userName: {
				AuthProvider: &clientcmdapi.AuthProviderConfig{
					Name: "oidc",
				},
			},
		},
	}
}

// buildKubeconfigWithExecCmd returns a kubeconfig whose exec block uses the
// given command/args verbatim — used to exercise the quad-state classifier
// branches (AWS Silent, kubelogin oidc-login SilentIfCached, etc.).
func buildKubeconfigWithExecCmd(ctxName, userName, cmd string, args []string) *clientcmdapi.Config {
	return &clientcmdapi.Config{
		Contexts: map[string]*clientcmdapi.Context{
			ctxName: {AuthInfo: userName, Cluster: "cluster1"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			userName: {
				Exec: &clientcmdapi.ExecConfig{
					Command:    cmd,
					Args:       args,
					APIVersion: "client.authentication.k8s.io/v1",
				},
			},
		},
	}
}

func TestClusterRequiresInteractiveAuth(t *testing.T) {
	cases := []struct {
		name        string
		cfg         *clientcmdapi.Config
		contextName string
		want        bool
	}{
		// Legacy cases (exec present → interactive because default exec
		// block in buildKubeconfigWithExec is kubelogin --login=interactive,
		// which classifies LikelyInteractive).
		{"exec present (likely interactive)", buildKubeconfigWithExec("ctx1", "user1"), "ctx1", true},
		{"exec absent (token only)", buildKubeconfigWithToken("ctx1", "user1"), "ctx1", false},
		{"auth-provider only (oidc)", buildKubeconfigWithAuthProvider("ctx1", "user1"), "ctx1", false},
		{"missing context", buildKubeconfigWithExec("ctx1", "user1"), "missing", false},
		{"empty AuthInfo", &clientcmdapi.Config{
			Contexts: map[string]*clientcmdapi.Context{
				"ctx1": {AuthInfo: "", Cluster: "cluster1"},
			},
		}, "ctx1", false},
		{"missing user in AuthInfos", &clientcmdapi.Config{
			Contexts: map[string]*clientcmdapi.Context{
				"ctx1": {AuthInfo: "ghost", Cluster: "cluster1"},
			},
			AuthInfos: map[string]*clientcmdapi.AuthInfo{},
		}, "ctx1", false},
		{"nil config", nil, "ctx1", false},

		// Quad-state cases.
		{"AWS EKS (Silent → not interactive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "aws", []string{"eks", "get-token", "--cluster-name", "prod"}),
			"ctx1", false},
		{"gke-gcloud (Silent → not interactive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "gke-gcloud-auth-plugin", nil),
			"ctx1", false},
		{"doctl (Silent → not interactive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "doctl",
				[]string{"kubernetes", "cluster", "kubeconfig", "exec-credential", "--version=v1beta1"}),
			"ctx1", false},
		{"kubelogin azurecli (Silent → not interactive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "kubelogin", []string{"--login=azurecli"}),
			"ctx1", false},
		{"unknown command (Unknown → interactive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "weird-tool", []string{"go"}),
			"ctx1", true},
		{"pinniped browser_authcode (LikelyInteractive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "pinniped",
				[]string{"--upstream-identity-provider-flow=browser_authcode"}),
			"ctx1", true},
		// The former cache plugins (tsh / nebius) now classify Unknown (removed
		// the SilentIfCached rows); Unknown still gates at the UX layer → true. No
		// file is read, so these are deterministic regardless of the dev box state.
		// Load-bearing: guards that a reclassified cache plugin stays click-to-connect.
		{"tsh kube credentials (now Unknown → interactive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "tsh", []string{"kube", "credentials"}),
			"ctx1", true},
		{"nebius cluster get-token (now Unknown → interactive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "nebius",
				[]string{"cluster", "get-token", "--profile", "p"}),
			"ctx1", true},
		// Full-path Silent must NOT be over-gated (basename → aws → Silent).
		{"full-path aws eks (Silent → not interactive)",
			buildKubeconfigWithExecCmd("ctx1", "u", "/usr/local/bin/aws",
				[]string{"eks", "get-token", "--cluster-name", "prod"}),
			"ctx1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cm := newTestCM(t)
			cm.appConfig = &config.Config{}
			got := cm.clusterRequiresInteractiveAuth(tc.cfg, tc.contextName)
			if got != tc.want {
				t.Fatalf("want %v, got %v", tc.want, got)
			}
		})
	}
}

func TestClusterRequiresInteractiveAuth_NilCM(t *testing.T) {
	// Nil-receiver guard: method must not panic and must return false (no
	// memo / no config to consult — same pattern as DeferExecAuthProbeEnabled).
	var cm *ClusterManager
	cfg := buildKubeconfigWithExec("ctx1", "user1")
	if got := cm.clusterRequiresInteractiveAuth(cfg, "ctx1"); got != false {
		t.Fatalf("nil-cm: want false, got %v", got)
	}
}

// TestExecRequiresInteractiveAcquire exercises the shared predicate behind both
// the click-to-connect decision and the no-acquire gate. Every
// class except Silent gates → true; the former cache plugins now classify Unknown
// and stay in the interactive branch.
func TestExecRequiresInteractiveAcquire(t *testing.T) {
	exec := func(cmd string, args ...string) *clientcmdapi.ExecConfig {
		return &clientcmdapi.ExecConfig{Command: cmd, Args: args, APIVersion: "client.authentication.k8s.io/v1"}
	}
	cases := []struct {
		name string
		exec *clientcmdapi.ExecConfig
		want bool
	}{
		{"nil exec → false", nil, false},
		{"silent aws → false", exec("aws", "eks", "get-token"), false},
		{"likely-interactive kubelogin → true", exec("kubelogin", "--login=interactive"), true},
		{"unknown plugin → true", exec("totally-unrecognized-plugin"), true},
		{"former cache plugin tsh (now Unknown) → true", exec("tsh", "kube", "credentials"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cm := newTestCM(t)
			cm.appConfig = &config.Config{}
			if got := cm.execRequiresInteractiveAcquire(tc.exec); got != tc.want {
				t.Fatalf("want %v, got %v", tc.want, got)
			}
		})
	}

	// Nil-receiver guard (S2): must not panic and must return false even for a
	// LikelyInteractive plugin — the cm==nil guard returns false ahead of
	// classification.
	t.Run("nil cm → false", func(t *testing.T) {
		var cm *ClusterManager
		if got := cm.execRequiresInteractiveAcquire(exec("kubelogin", "--login=interactive")); got != false {
			t.Fatalf("nil-cm: want false, got %v", got)
		}
	})
}

// TestResumeSuspendedInformers_NilPool covers the nil-pool delegation branch:
// embedded mode / CMs without an InformerPool have nothing to resume, so the
// method must no-op and return nil (not panic). The memo-flush the prior test
// asserted was removed.
func TestResumeSuspendedInformers_NilPool(t *testing.T) {
	cm := newTestCM(t) // informerPool is nil
	if err := cm.ResumeSuspendedInformers("cluster-x"); err != nil {
		t.Fatalf("nil pool: want nil error, got %v", err)
	}
}

func TestInitialStatusForCluster(t *testing.T) {
	os.Unsetenv("SCOUT_DEFER_EXEC_AUTH_PROBE")
	t.Cleanup(func() { os.Unsetenv("SCOUT_DEFER_EXEC_AUTH_PROBE") })

	// Default exec block is kubelogin --login=interactive → LikelyInteractive
	// (matches the legacy "exec present → UNVERIFIED in embedded mode"
	// behaviour).
	execCfg := buildKubeconfigWithExec("ctx1", "user1")
	tokenCfg := buildKubeconfigWithToken("ctx1", "user1")
	// Silent exec (AWS EKS) — even in embedded mode this stays UNKNOWN
	// because the classifier no longer flips silent plugins to UNVERIFIED.
	awsCfg := buildKubeconfigWithExecCmd("ctx1", "user1", "aws", []string{"eks", "get-token"})

	cases := []struct {
		name    string
		appCfg  *config.Config
		kubeCfg *clientcmdapi.Config
		ctxName string
		want    pbv1.ClusterStatus
	}{
		// matrix: {exec,non-exec} × {embedded,standalone}
		{"exec + embedded", &config.Config{Embedded: true}, execCfg, "ctx1",
			pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED},
		{"exec + standalone", &config.Config{Embedded: false}, execCfg, "ctx1",
			pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
		{"non-exec + embedded", &config.Config{Embedded: true}, tokenCfg, "ctx1",
			pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
		{"non-exec + standalone", &config.Config{Embedded: false}, tokenCfg, "ctx1",
			pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
		// edge: nil appCfg → UNKNOWN (no panic). The method's
		// cm.appConfig != nil guard handles this exactly as the old free
		// function's appCfg != nil did.
		{"nil appCfg", nil, execCfg, "ctx1",
			pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
		// Silent AWS EKS plugin in embedded mode stays UNKNOWN.
		{"silent AWS + embedded", &config.Config{Embedded: true}, awsCfg, "ctx1",
			pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cm := newTestCM(t)
			cm.appConfig = tc.appCfg
			got := cm.initialStatusForCluster(tc.kubeCfg, tc.ctxName)
			if got != tc.want {
				t.Fatalf("want %v, got %v", tc.want, got)
			}
		})
	}
}

// TestShouldBypassBuiltinAuth covers all 3 PluginClass values.
// Exhaustive enum coverage protects against accidental policy regressions: any
// future addition to PluginClass requires updating this table AND the
// shouldBypassBuiltinAuth switch.
func TestShouldBypassBuiltinAuth(t *testing.T) {
	cases := []struct {
		name  string
		class PluginClass
		want  bool
	}{
		{"Silent → bypass (we own the credential fetch)", Silent, true},
		// LikelyInteractive joined the bypass set — the execfork Engine is
		// ctx-killable for browser-flow plugins too, so orphan-safety is now
		// universal and the built-in (unkillable) authenticator is never used.
		{"LikelyInteractive → bypass (ctx-killable fork engine)", LikelyInteractive, true},
		// Unknown is in the bypass set — routed through Scout's
		// ctx-honouring ExecAuthRoundTripper rather than the unkillable built-in.
		{"Unknown → bypass (ctx-honouring RT + procgroup kill)", Unknown, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldBypassBuiltinAuth(tc.class)
			if got != tc.want {
				t.Fatalf("shouldBypassBuiltinAuth(%v): want %v, got %v", tc.class, tc.want, got)
			}
		})
	}
}

// TestBackgroundAcquireAllowed_Behavioral covers the behavioral gate:
// outside cooldown, Silent and Unknown get one silent attempt (true), while
// LikelyInteractive is skipped (the doomed attempt — false). nil exec → false. The
// cooldown branch (engine in cooldown → refuse even a Silent plugin) is exercised
// with a real Engine armed via ArmCooldownForTest, which arms the
// FOREVER sentinel — so this case tests the STICKY gate and is deliberately NOT
// time-dependent. The finite-TTL boundary lives in the execauth package's own
// clock-injected cases; the class routing asserted here is unchanged by it, and that
// is the point: the reader heals because the state beneath it expires,
// not because the reader learned about classes. The full timeout-kill → cooldown →
// gate-refuses flow is covered end-to-end in the integration storm test.
func TestBackgroundAcquireAllowed_Behavioral(t *testing.T) {
	exec := func(cmd string, args ...string) *clientcmdapi.ExecConfig {
		return &clientcmdapi.ExecConfig{Command: cmd, Args: args, APIVersion: "client.authentication.k8s.io/v1"}
	}

	// Class routing with a NIL engine (the cooldown read is skipped; the nil engine
	// must NOT change the class decision — Silent still self-mints, as before).
	classCases := []struct {
		name string
		exec *clientcmdapi.ExecConfig
		want bool
	}{
		{"nil exec → false", nil, false},
		{"Silent aws → true (self-mint)", exec("aws", "eks", "get-token"), true},
		{"Unknown plugin → true (one behavioral attempt)", exec("totally-unrecognized-plugin"), true},
		{"former cache plugin nebius (now Unknown) → true", exec("nebius", "cluster", "get-token"), true},
		{"LikelyInteractive kubelogin → false (doomed attempt skipped)", exec("kubelogin", "--login=interactive"), false},
	}
	for _, tc := range classCases {
		t.Run(tc.name, func(t *testing.T) {
			cm := newTestCM(t) // execAuthEngine is nil
			if got := cm.backgroundAcquireAllowed(tc.exec, "ctx"); got != tc.want {
				t.Fatalf("backgroundAcquireAllowed(%v) = %v, want %v", tc.exec, got, tc.want)
			}
		})
	}

	// Cooldown overrides the class decision: a cluster in cooldown is refused even
	// for a Silent plugin (the storm cap — until ProbeCluster clears it).
	t.Run("cooldown refuses even Silent; ClearCooldown re-enables", func(t *testing.T) {
		cm := newTestCM(t)
		cm.execAuthEngine = execauth.NewEngine(context.Background(), 30*time.Second, 30*time.Second, time.Second, nil)
		t.Cleanup(cm.execAuthEngine.Shutdown)

		const ctx = "cooldown-ctx"
		silent := exec("aws", "eks", "get-token")

		if !cm.backgroundAcquireAllowed(silent, ctx) {
			t.Fatalf("precondition: Silent outside cooldown must be allowed")
		}
		cm.execAuthEngine.ArmCooldownForTest(ctx)
		if cm.backgroundAcquireAllowed(silent, ctx) {
			t.Fatalf("a cluster in cooldown must be refused even for a Silent plugin")
		}
		// A sibling cluster is unaffected (per-cluster cooldown).
		if !cm.backgroundAcquireAllowed(silent, "other-ctx") {
			t.Fatalf("cooldown must be per-cluster — a sibling must still be allowed")
		}
		cm.ClearAuthCooldown(ctx)
		if !cm.backgroundAcquireAllowed(silent, ctx) {
			t.Fatalf("ClearAuthCooldown must re-enable the background acquire")
		}
	})

	// nil-engine guard wraps ONLY the cooldown read — nil-receiver CM is still safe.
	t.Run("nil cm → false", func(t *testing.T) {
		var cm *ClusterManager
		if cm.backgroundAcquireAllowed(exec("aws", "eks", "get-token"), "ctx") {
			t.Fatalf("nil-cm must return false")
		}
	})
}

// fakeSuspendPool records SuspendCluster invocations. The widened
// InformerPoolInterface now has exactly three methods —
// InvalidateCluster, ResumeCluster, SuspendCluster — so stub all three by hand
// (the embed-the-interface trick would hide a future method addition behind a
// nil-panic for a 3-method surface).
type fakeSuspendPool struct {
	suspendCalls map[string]int
}

func (f *fakeSuspendPool) InvalidateCluster(clusterName string) error { return nil }
func (f *fakeSuspendPool) ResumeCluster(clusterName string)           {}
func (f *fakeSuspendPool) IsSuspended(clusterName string) bool        { return false }

func (f *fakeSuspendPool) SuspendCluster(clusterName string) error {
	if f.suspendCalls == nil {
		f.suspendCalls = map[string]int{}
	}
	f.suspendCalls[clusterName]++
	return nil
}

// TestSoftHoldOnSignInExpired_SuspendsAndRedsOnce proves the data-plane
// convergence seam: one call suspends the cluster's informers exactly once AND
// lands the cluster UNHEALTHY + NEEDS_AUTH (the same outcome the informer
// watch-break backstop would eventually produce, but driven early).
func TestSoftHoldOnSignInExpired_SuspendsAndRedsOnce(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &fakeSuspendPool{}
	cm.informerPool = pool

	cm.SoftHoldOnSignInExpired("cluster1")

	if pool.suspendCalls["cluster1"] != 1 {
		t.Fatalf("SuspendCluster calls = %d, want 1", pool.suspendCalls["cluster1"])
	}

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	reason := cm.clusters["cluster1"].Reason
	cm.clustersMutex.RUnlock()

	if status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY {
		t.Fatalf("status = %v, want UNHEALTHY", status)
	}
	if reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH {
		t.Fatalf("reason = %v, want NEEDS_AUTH", reason)
	}
}

// TestSoftHoldOnSignInExpired_SilentStaysOKNotPaused is the cross-platform
// regression guard for the classSilent projection-gate. A Silent (aws eks get-token)
// cluster hitting a routine sign-in-expiry must NOT suspend its informer and must NOT
// stamp NEEDS_AUTH — the owner stays OK and it re-resolves silently. Unit-layer,
// no build tag, no skipOnWindows → covers Windows (the gap the POSIX-only
// integration sweep leaves open).
func TestSoftHoldOnSignInExpired_SilentStaysOKNotPaused(t *testing.T) {
	const id = "silent-cluster"
	clusters := map[string]*Cluster{
		id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &fakeSuspendPool{}
	cm.informerPool = pool

	// Silent KUBECONFIG via the shared helper. The synthetic https:// host makes
	// client-go attach the ExecProvider so the class read sees aws eks get-token →
	// Silent. The helper Setenvs KUBECONFIG.
	writeSilentExecKubeconfigShared(t, id, "https://10.255.255.1:443")

	cm.SoftHoldOnSignInExpired(id)

	if pool.suspendCalls[id] != 0 {
		t.Fatalf("Silent cluster: SuspendCluster calls = %d, want 0 (gate must skip the projection)", pool.suspendCalls[id])
	}
	cm.clustersMutex.RLock()
	gotStatus := cm.clusters[id].Status
	gotReason := cm.clusters[id].Reason
	cm.clustersMutex.RUnlock()
	if gotStatus == pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY {
		t.Fatalf("Silent cluster status = UNHEALTHY, want unchanged (HEALTHY) — projection must be skipped")
	}
	if gotReason == pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH {
		t.Fatalf("Silent cluster reason = NEEDS_AUTH, want unchanged — gate must not stamp NEEDS_AUTH")
	}
}

// TestSoftHoldOnSignInExpired_IdempotentOnRepeat proves a second call on an
// already-soft-held cluster is a safe no-op: the status stays UNHEALTHY +
// NEEDS_AUTH and nothing panics (the real pool early-returns on p.suspended;
// RecordProbeResult is last-writer-wins, so no debounce state is needed).
func TestSoftHoldOnSignInExpired_IdempotentOnRepeat(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &fakeSuspendPool{}
	cm.informerPool = pool

	cm.SoftHoldOnSignInExpired("cluster1")
	cm.SoftHoldOnSignInExpired("cluster1") // repeat — must be a safe no-op

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	reason := cm.clusters["cluster1"].Reason
	cm.clustersMutex.RUnlock()

	if status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY {
		t.Fatalf("status after repeat = %v, want UNHEALTHY", status)
	}
	if reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH {
		t.Fatalf("reason after repeat = %v, want NEEDS_AUTH", reason)
	}
}

// TestSoftHoldOnSignInExpired_NilPoolNoOp proves the seam is nil-pool-safe:
// in server/standalone (nil informerPool, Silent pod-SA creds where
// IsSignInExpired never fires) the call returns without panic and does not red
// any cluster.
func TestSoftHoldOnSignInExpired_NilPoolNoOp(t *testing.T) {
	cm := newTestCM(t) // informerPool left nil
	cm.SoftHoldOnSignInExpired("cluster1")
}

// errSuspendPool always fails SuspendCluster, exercising the seam's error-log
// branch (cluster_auth_detect.go:233-237).
type errSuspendPool struct{ calls int }

func (e *errSuspendPool) InvalidateCluster(clusterName string) error { return nil }
func (e *errSuspendPool) ResumeCluster(clusterName string)           {}
func (e *errSuspendPool) IsSuspended(clusterName string) bool        { return false }
func (e *errSuspendPool) SuspendCluster(clusterName string) error {
	e.calls++
	return context.DeadlineExceeded
}

// TestSoftHoldOnSignInExpired_SuspendErrorStillReds proves the red path is NOT
// gated on a successful suspend: when SuspendCluster fails (logged, not returned),
// the seam STILL drives RecordProbeResult → UNHEALTHY + NEEDS_AUTH. A suspend
// failure must never leave a sign-in-expired cluster looking green.
func TestSoftHoldOnSignInExpired_SuspendErrorStillReds(t *testing.T) {
	clusters := map[string]*Cluster{
		"cluster1": mockCluster("cluster1", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
	}
	cm := createTestClusterManager(t, clusters)
	pool := &errSuspendPool{}
	cm.informerPool = pool

	cm.SoftHoldOnSignInExpired("cluster1")

	if pool.calls != 1 {
		t.Fatalf("SuspendCluster calls = %d, want 1 (attempted even though it errors)", pool.calls)
	}

	cm.clustersMutex.RLock()
	status := cm.clusters["cluster1"].Status
	reason := cm.clusters["cluster1"].Reason
	cm.clustersMutex.RUnlock()

	if status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY {
		t.Fatalf("status = %v, want UNHEALTHY (suspend failure must not block red)", status)
	}
	if reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH {
		t.Fatalf("reason = %v, want NEEDS_AUTH", reason)
	}
}

// TestIsSilentClass_EdgeBranches augments the coverage for the exported
// disarm-safe class reader IsSilentClass (several callers share it). The
// baseline tests drive only the Silent→true branch through the informer/funnel
// seams; this exercises the method's own decision branches directly:
//   - nil receiver → false (server/embedded callers that never constructed a CM);
//   - cluster not seeded → rawRestConfigForContext err → false;
//   - non-exec (static token) kubeconfig → nil ExecProvider → false (the genuine
//     non-exec sign-in expiry still projects — no behavior change for non-Silent);
//   - Interactive / Unknown exec → ClassifyExecPlugin != Silent → false;
//   - Silent exec (aws eks get-token) → true.
//
// Config-only, no token acquire, cross-platform (no build tag / no skipOnWindows).
func TestIsSilentClass_EdgeBranches(t *testing.T) {
	t.Run("nil_receiver_is_false", func(t *testing.T) {
		var cm *ClusterManager
		if cm.IsSilentClass("any") {
			t.Fatal("nil receiver must report false")
		}
	})

	t.Run("unseeded_cluster_rawconfig_err_is_false", func(t *testing.T) {
		// Seed a DIFFERENT cluster so clusterExists(queried)==false →
		// rawRestConfigForContext returns the not-found err → false.
		clusters := map[string]*Cluster{
			"seeded": mockCluster("seeded", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)
		if cm.IsSilentClass("not-seeded") {
			t.Fatal("unseeded cluster (rawRestConfigForContext err) must report false")
		}
	})

	classCases := []struct {
		name  string
		write func(t *testing.T, ctx, server string) string
		want  bool
	}{
		{"non_exec_token_is_false", writeTokenKubeconfigShared, false},
		{"interactive_exec_is_false", writeInteractiveExecKubeconfigShared, false},
		{"unknown_exec_is_false", writeUnknownExecKubeconfigShared, false},
		{"silent_exec_is_true", writeSilentExecKubeconfigShared, true},
	}
	for _, tc := range classCases {
		t.Run(tc.name, func(t *testing.T) {
			const id = "edge-cluster"
			clusters := map[string]*Cluster{
				id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
			}
			cm := createTestClusterManager(t, clusters)
			tc.write(t, id, "https://10.255.255.1:443")
			if got := cm.IsSilentClass(id); got != tc.want {
				t.Fatalf("IsSilentClass(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// TestIsStaticCredCluster covers the disarm-safe static-cred reader that gates the
// NEEDS_AUTH projection in processValidationResult.
// POSITIVELY-static = resolves a config with NEITHER exec plugin NOR OIDC auth-provider.
// The load-bearing branch is `unseeded → err → FALSE`: uncertainty must NOT be classified
// static, so existing NEEDS_AUTH tests (which run on a bare cluster with no $KUBECONFIG)
// keep their behaviour. Config-only, cross-platform.
func TestIsStaticCredCluster(t *testing.T) {
	t.Run("nil_receiver_is_false", func(t *testing.T) {
		var cm *ClusterManager
		if cm.isStaticCredCluster("any") {
			t.Fatal("nil receiver must report false")
		}
	})

	t.Run("unseeded_cluster_rawconfig_err_is_false", func(t *testing.T) {
		// Uncertainty (rawRestConfigForContext err) must NOT be classified static —
		// otherwise existing NEEDS_AUTH assertions on bare mockClusters would flip.
		clusters := map[string]*Cluster{
			"seeded": mockCluster("seeded", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
		}
		cm := createTestClusterManager(t, clusters)
		if cm.isStaticCredCluster("not-seeded") {
			t.Fatal("unseeded cluster (rawRestConfigForContext err) must report false (not static on uncertainty)")
		}
	})

	classCases := []struct {
		name  string
		write func(t *testing.T, ctx, server string) string
		want  bool
	}{
		{"client_cert_is_true", writeClientCertKubeconfigShared, true},
		{"static_token_is_true", writeTokenKubeconfigShared, true},
		{"oidc_auth_provider_is_false", writeOIDCAuthProviderKubeconfigShared, false},
		{"interactive_exec_is_false", writeInteractiveExecKubeconfigShared, false},
		{"silent_exec_is_false", writeSilentExecKubeconfigShared, false},
	}
	for _, tc := range classCases {
		t.Run(tc.name, func(t *testing.T) {
			const id = "static-edge-cluster"
			clusters := map[string]*Cluster{
				id: mockCluster(id, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY),
			}
			cm := createTestClusterManager(t, clusters)
			tc.write(t, id, "https://10.255.255.1:443")
			if got := cm.isStaticCredCluster(id); got != tc.want {
				t.Fatalf("isStaticCredCluster(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

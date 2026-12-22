// cluster_client_test.go — shared unit-test helpers for the cluster_client /
// exec_resolve test suites.
//
// The lazy fork-RT path this file used to cover
// (GetClientForContextNonInteractive nil-guard + the wrapExecAuthIfBypass
// decision-branch suite) was DELETED — every consumer migrated to the eager
// GetExecRestConfig path. The non-exec no-op is now covered by GetExecRestConfig's
// short-circuit (exec_resolve_test.go); the gate-survival is covered by
// execfork/exec_gate_test.go. What REMAINS here are the reusable
// fixtures (newBypassTestCM + the per-class ExecProvider builders) consumed by
// exec_resolve_test.go's gate / contextual-chain / 401-RT cases.
package kubernetes

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// newBypassTestCM constructs a minimally-wired ClusterManager for helper-level
// tests. Only the fields the eager resolve touches are populated: `logger` +
// `execAuthEngine` (the per-CM execfork engine). No kubeconfig load, no goroutine
// spawn, no on-disk state.
func newBypassTestCM(t *testing.T) *ClusterManager {
	t.Helper()
	log, err := logpkg.New(logpkg.DefaultConfig())
	require.NoError(t, err)
	engine := execauth.NewEngine(
		context.Background(),
		execauth.InteractiveTimeout(),
		execauth.NonInteractiveTimeout(),
		execauth.KillGrace(),
		log,
	)
	return &ClusterManager{logger: log, execAuthEngine: engine}
}

// silentExecProvider returns a Silent-class ExecProvider (aws eks get-token
// pattern from exec_plugin_classifier.go).
func silentExecProvider() *clientcmdapi.ExecConfig {
	return &clientcmdapi.ExecConfig{
		APIVersion: "client.authentication.k8s.io/v1",
		Command:    "aws",
		Args:       []string{"eks", "get-token", "--cluster-name", "test"},
	}
}

// interactiveExecProvider returns a LikelyInteractive ExecProvider
// (kubelogin --login=interactive — InteractiveMode=Always falls into the
// priority-1 branch of ClassifyExecPlugin).
func interactiveExecProvider() *clientcmdapi.ExecConfig {
	return &clientcmdapi.ExecConfig{
		APIVersion:      "client.authentication.k8s.io/v1",
		Command:         "kubelogin",
		Args:            []string{"get-token"},
		InteractiveMode: clientcmdapi.AlwaysExecInteractiveMode,
	}
}

// unknownExecProvider returns an Unknown-class ExecProvider (no pattern-
// table match, no InteractiveMode=Always).
func unknownExecProvider() *clientcmdapi.ExecConfig {
	return &clientcmdapi.ExecConfig{
		APIVersion: "client.authentication.k8s.io/v1",
		Command:    "totally-unknown-binary",
	}
}

// --- reachability helper tests ---

// reachHelperCM extends newBypassTestCM with the fields probeReachability reads:
// a managerConfig (for ReachabilityProbeTimeout) and a clusters map.
func reachHelperCM(t *testing.T, clusters map[string]*Cluster) *ClusterManager {
	t.Helper()
	cm := newBypassTestCM(t)
	cm.managerConfig = &config.ClusterManagerConfig{ReachabilityProbeTimeout: time.Second}
	cm.clusters = clusters
	return cm
}

func TestReachabilityHostPort(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"https://10.0.0.1:6443", "10.0.0.1:6443", true},           // explicit port kept
		{"https://example.com", "example.com:443", true},           // no port → :443
		{"http://example.com", "example.com:80", true},             // http without port → :80
		{"HTTP://example.com", "example.com:80", true},             // scheme is case-insensitive
		{"https://[2001:db8::1]:6443", "[2001:db8::1]:6443", true}, // IPv6 bracketed
		{"https://[2001:db8::1]", "[2001:db8::1]:443", true},       // IPv6 + default port
		{"", "", false},           // empty → skip
		{"://bad url", "", false}, // unparseable → skip
	}
	for _, tc := range cases {
		got, ok := reachabilityHostPort(tc.in)
		assert.Equal(t, tc.ok, ok, "ok for %q", tc.in)
		assert.Equal(t, tc.want, got, "host:port for %q", tc.in)
	}
}

func TestProbeReachability(t *testing.T) {
	t.Run("reachability helper edge skip: embedded → no demote", func(t *testing.T) {
		cm := reachHelperCM(t, map[string]*Cluster{
			"c": {ID: "c", Server: "https://10.0.0.1:6443"},
		})
		cm.embeddedRestConfig = &rest.Config{}
		dialed := false
		cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) {
			dialed = true
			return nil, nil
		}
		_, skip, _ := cm.probeReachability("c")
		assert.True(t, skip, "embedded mode → skip")
		assert.False(t, dialed, "dialer must NOT be invoked in embedded mode")
	})

	t.Run("reachability helper edge skip: hasProxy → no demote", func(t *testing.T) {
		cm := reachHelperCM(t, map[string]*Cluster{
			"c": {ID: "c", Server: "https://10.0.0.1:6443", hasProxy: true},
		})
		dialed := false
		cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) {
			dialed = true
			return nil, nil
		}
		_, skip, _ := cm.probeReachability("c")
		assert.True(t, skip, "hasProxy → skip")
		assert.False(t, dialed, "proxy cluster: direct dial must NOT fire")
	})

	t.Run("reachability helper edge skip: empty/unparseable host → no demote", func(t *testing.T) {
		cm := reachHelperCM(t, map[string]*Cluster{
			"empty": {ID: "empty", Server: ""},
			"bad":   {ID: "bad", Server: "://bad url"},
		})
		dialed := false
		cm.reachabilityDialFn = func(_, _ string, _ time.Duration) (net.Conn, error) {
			dialed = true
			return nil, nil
		}
		_, skipEmpty, _ := cm.probeReachability("empty")
		_, skipBad, _ := cm.probeReachability("bad")
		assert.True(t, skipEmpty, "empty host → skip")
		assert.True(t, skipBad, "unparseable host → skip")
		assert.False(t, dialed, "no dial when the host cannot be parsed")
		// Unknown cluster also skips.
		_, skipUnknown, _ := cm.probeReachability("nope")
		assert.True(t, skipUnknown, "unknown cluster → skip")
	})

	t.Run("helper never builds a clientset / never calls ServerVersion", func(t *testing.T) {
		cm := reachHelperCM(t, map[string]*Cluster{
			"c": {ID: "c", Server: "https://10.0.0.1:6443"},
		})
		calls := 0
		var gotAddr string
		cm.reachabilityDialFn = func(_, addr string, _ time.Duration) (net.Conn, error) {
			calls++
			gotAddr = addr
			c, _ := net.Pipe()
			return c, nil
		}
		reachable, skip, dialErr := cm.probeReachability("c")
		assert.Equal(t, 1, calls, "injected dialer is the SOLE network touch")
		assert.Equal(t, "10.0.0.1:6443", gotAddr, "dial target derived from cluster.Server")
		assert.True(t, reachable)
		assert.False(t, skip)
		assert.NoError(t, dialErr)
	})
}

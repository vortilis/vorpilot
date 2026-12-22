// exec_launch_gate_test.go — tests for the TCP check that runs before a background
// validation may launch an exec plugin (exec_launch_gate.go): an unreachable
// server gets the failed-GET verdict with zero plugin launches, a reachable one
// launches as before, a proxy (kubeconfig or environment) skips the check, a
// non-exec cluster is never dialed, and the single-cluster revalidation and the
// kubeconfig-change path follow the same rule. The plugin is a real script named gke-gcloud-auth-plugin (Silent
// class, so the pass routes it to the full bucket) that counts its launches.
// POSIX-only: the fake plugin is a shell script.
package kubernetes

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes/execauth"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

const gateCtx = "gke-gate"

// gateFixture is a ClusterManager over a one-context kubeconfig whose user runs
// a counting gke-gcloud-auth-plugin, plus the file the plugin appends to.
type gateFixture struct {
	cm      *ClusterManager
	counter string
}

// launches returns how many times the fake plugin ran.
func (f gateFixture) launches(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(f.counter)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	require.NoError(t, err)
	return len(b)
}

// newGateFixture writes the plugin script and kubeconfig, points $KUBECONFIG at it
// and wires an exec engine. proxyURL, when set, goes into the kubeconfig cluster.
func newGateFixture(t *testing.T, proxyURL string) gateFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake exec plugin is a shell script")
	}
	dir := t.TempDir()
	counter := filepath.Join(dir, "launches")
	plugin := filepath.Join(dir, "gke-gcloud-auth-plugin")
	script := "#!/bin/sh\nprintf x >> " + counter + "\n" + tokenPluginScript("tok-gate") + "\n"
	require.NoError(t, os.WriteFile(plugin, []byte(script), 0o700))

	cfg := clientcmdapi.NewConfig()
	// 127.0.0.1:1 refuses at once, so a launched validation fails fast on its GET.
	cfg.Clusters[gateCtx] = &clientcmdapi.Cluster{Server: "https://127.0.0.1:1", ProxyURL: proxyURL}
	cfg.AuthInfos[gateCtx] = &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{
		APIVersion:      eagerExecAPIV1,
		Command:         plugin,
		InteractiveMode: clientcmdapi.NeverExecInteractiveMode,
	}}
	cfg.Contexts[gateCtx] = &clientcmdapi.Context{Cluster: gateCtx, AuthInfo: gateCtx}
	cfg.CurrentContext = gateCtx
	path := filepath.Join(dir, "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))
	t.Setenv("KUBECONFIG", path)

	log, err := logpkg.New(logpkg.DefaultConfig())
	require.NoError(t, err)
	cm, err := NewClusterManager(nil, log)
	require.NoError(t, err)
	cm.execAuthEngine = execauth.NewEngine(context.Background(),
		execauth.InteractiveTimeout(), execauth.NonInteractiveTimeout(), execauth.KillGrace(), log)
	t.Cleanup(cm.execAuthEngine.Shutdown)
	cm.managerConfig.ValidationTimeout = 5 * time.Second
	cm.managerConfig.ReachabilityProbeTimeout = time.Second
	cm.envProxyFn = noEnvProxy
	require.Contains(t, cm.clusters, gateCtx)
	return gateFixture{cm: cm, counter: counter}
}

func noEnvProxy(*url.URL) (*url.URL, error) { return nil, nil }

// countingDial wraps a dial outcome and counts the calls.
func countingDial(calls *int, ok bool) func(string, string, time.Duration) (net.Conn, error) {
	return func(_, addr string, _ time.Duration) (net.Conn, error) {
		*calls++
		if ok {
			c, _ := net.Pipe()
			return c, nil
		}
		return nil, errors.New("dial tcp " + addr + ": i/o timeout")
	}
}

func clusterVerdict(cm *ClusterManager, id string) (pbv1.ClusterStatus, pbv1.ClusterStatusReason, string) {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	c := cm.clusters[id]
	return c.Status, c.Reason, c.ErrorMessage
}

func runPeriodicPass(cm *ClusterManager) {
	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
}

func TestExecLaunchGate_Pass(t *testing.T) {
	t.Run("unreachable server: no launch, failed-GET verdict", func(t *testing.T) {
		f := newGateFixture(t, "")
		dials := 0
		f.cm.reachabilityDialFn = countingDial(&dials, false)

		runPeriodicPass(f.cm)

		assert.Equal(t, 1, dials)
		assert.Equal(t, 0, f.launches(t), "the plugin must not run for an unreachable server")
		status, reason, msg := clusterVerdict(f.cm, gateCtx)
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status)
		assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, reason, "connectivity, not NEEDS_AUTH")
		assert.Contains(t, msg, `cluster "gke-gate" is unavailable`)
		assert.Contains(t, msg, "i/o timeout")
	})

	t.Run("reachable server: the plugin runs as before", func(t *testing.T) {
		f := newGateFixture(t, "")
		dials := 0
		f.cm.reachabilityDialFn = countingDial(&dials, true)

		runPeriodicPass(f.cm)

		assert.Equal(t, 1, dials)
		assert.Equal(t, 1, f.launches(t))
	})

	t.Run("kubeconfig proxy-url: no check, the plugin runs", func(t *testing.T) {
		f := newGateFixture(t, "http://127.0.0.1:3128")
		dials := 0
		f.cm.reachabilityDialFn = countingDial(&dials, false)

		runPeriodicPass(f.cm)

		assert.Equal(t, 0, dials)
		assert.Equal(t, 1, f.launches(t))
	})

	t.Run("environment proxy: no check, the plugin runs", func(t *testing.T) {
		f := newGateFixture(t, "")
		f.cm.envProxyFn = func(*url.URL) (*url.URL, error) { return url.Parse("http://proxy.example:3128") }
		dials := 0
		f.cm.reachabilityDialFn = countingDial(&dials, false)

		runPeriodicPass(f.cm)

		assert.Equal(t, 0, dials)
		assert.Equal(t, 1, f.launches(t))
	})
}

func TestExecLaunchGate_NonExecClusterNotDialed(t *testing.T) {
	writeTokenKubeconfigShared(t, "static", "https://127.0.0.1:1")
	log, err := logpkg.New(logpkg.DefaultConfig())
	require.NoError(t, err)
	cm, err := NewClusterManager(nil, log)
	require.NoError(t, err)
	dials := 0
	cm.reachabilityDialFn = countingDial(&dials, false)

	assert.NoError(t, cm.execLaunchGate("static"))
	assert.NoError(t, cm.execLaunchGate("absent"), "an unknown or remote name is not gated")
	assert.Equal(t, 0, dials)
}

func TestExecLaunchGate_SingleValidation(t *testing.T) {
	t.Run("unreachable: no launch", func(t *testing.T) {
		f := newGateFixture(t, "")
		dials := 0
		f.cm.reachabilityDialFn = countingDial(&dials, false)

		require.True(t, f.cm.TriggerSingleValidation(gateCtx))

		assert.Equal(t, 1, dials)
		assert.Equal(t, 0, f.launches(t))
		status, _, msg := clusterVerdict(f.cm, gateCtx)
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, status)
		assert.Contains(t, msg, "i/o timeout")
	})

	t.Run("reachable: the plugin runs", func(t *testing.T) {
		f := newGateFixture(t, "")
		dials := 0
		f.cm.reachabilityDialFn = countingDial(&dials, true)

		require.True(t, f.cm.TriggerSingleValidation(gateCtx))

		assert.Equal(t, 1, f.launches(t))
	})
}

// A kubeconfig change (contexts ADDED or MODIFIED) validates outside the pass and
// goes through the same gate.
func TestExecLaunchGate_KubeconfigChange(t *testing.T) {
	for _, action := range []pbv1.ClusterUpdate_Action{pbv1.ClusterUpdate_ADDED, pbv1.ClusterUpdate_MODIFIED} {
		for _, reachable := range []bool{false, true} {
			name := action.String() + map[bool]string{false: " unreachable", true: " reachable"}[reachable]
			t.Run(name, func(t *testing.T) {
				f := newGateFixture(t, "")
				dials := 0
				f.cm.reachabilityDialFn = countingDial(&dials, reachable)
				change := ClusterChange{ClusterID: gateCtx, Action: action}

				if action == pbv1.ClusterUpdate_ADDED {
					f.cm.processAddedCluster(context.Background(), change)
				} else {
					f.cm.processModifiedCluster(context.Background(), change)
				}

				assert.Equal(t, 1, dials)
				want := 0
				if reachable {
					want = 1
				}
				assert.Equal(t, want, f.launches(t))
			})
		}
	}
}

// envProxyApplies with the real x/net rule (no seam): HTTPS_PROXY applies to an
// https server unless NO_PROXY names it.
func TestEnvProxyApplies(t *testing.T) {
	cm := &ClusterManager{}
	clearProxyEnv := func(t *testing.T) {
		for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD"} {
			t.Setenv(k, "")
		}
	}

	t.Run("no proxy set", func(t *testing.T) {
		clearProxyEnv(t)
		assert.False(t, cm.envProxyApplies("https://10.0.0.1:6443"))
	})
	t.Run("HTTPS_PROXY applies", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:3128")
		assert.True(t, cm.envProxyApplies("https://10.0.0.1:6443"))
	})
	t.Run("NO_PROXY names the server", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:3128")
		t.Setenv("NO_PROXY", "10.0.0.0/8,.corp.example")
		assert.False(t, cm.envProxyApplies("https://10.0.0.1:6443"))
		assert.False(t, cm.envProxyApplies("https://api.corp.example"))
		assert.True(t, cm.envProxyApplies("https://api.other.example"))
	})
	t.Run("unparseable server: no proxy", func(t *testing.T) {
		clearProxyEnv(t)
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:3128")
		assert.False(t, cm.envProxyApplies("://bad url"))
	})
}

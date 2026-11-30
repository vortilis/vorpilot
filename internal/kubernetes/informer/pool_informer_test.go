// pool_informer_test.go — regression coverage for the
// informer-relist sign-in-expiry backstop class-gate. The production generation
// callback (pool_informer.go) consults p.clusterManager.IsSilentClass
// FIRST: a Silent cluster must NOT suspend and must NOT stamp NEEDS_AUTH (it stays OK
// / silent re-resolve); Interactive/Unknown must STILL suspend + record NEEDS_AUTH.
//
// Tests drive the real buildSharedInformer List callback with a fake dynamic client,
// while the class signal comes from a real kubeconfig. This avoids invoking a live
// exec plugin and still verifies the production projection closure.
package informer

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
	clientcmd "k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func poolSeamLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	l, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	return l
}

// writeSeamExecKubeconfig writes a single-context kubeconfig with the given exec
// command/args (https:// synthetic host so client-go attaches the ExecProvider) and
// points $KUBECONFIG at it. Mirrors the internal/kubernetes shared builder idiom.
func writeSeamExecKubeconfig(t *testing.T, contextName, command string, args []string) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[contextName] = &clientcmdapi.Cluster{Server: "https://10.255.255.1:443", InsecureSkipTLSVerify: true}
	cfg.AuthInfos[contextName] = &clientcmdapi.AuthInfo{
		Exec: &clientcmdapi.ExecConfig{
			APIVersion:      "client.authentication.k8s.io/v1",
			Command:         command,
			Args:            args,
			InteractiveMode: clientcmdapi.IfAvailableExecInteractiveMode,
		},
	}
	cfg.Contexts[contextName] = &clientcmdapi.Context{Cluster: contextName, AuthInfo: contextName}
	cfg.CurrentContext = contextName
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	t.Setenv("KUBECONFIG", path)
	return path
}

// seamClusterManager builds a real *kubernetes.ClusterManager over the given exec
// kubeconfig so IsSilentClass resolves the intended class (config-only, no acquire).
func seamClusterManager(t *testing.T, contextName, command string, args []string) *kubernetes.ClusterManager {
	t.Helper()
	writeSeamExecKubeconfig(t, contextName, command, args)
	cm, err := kubernetes.NewClusterManager(nil, poolSeamLogger(t))
	if err != nil {
		t.Fatalf("NewClusterManager: %v", err)
	}
	t.Cleanup(func() { _ = cm.Stop() }) // goleak: stop the ExecReaper started at construction
	if err := cm.RefreshConfig(); err != nil {
		t.Fatalf("RefreshConfig: %v", err)
	}
	return cm
}

func startProductionSignInExpiredInformer(
	t *testing.T,
	cm *kubernetes.ClusterManager,
	clusterName string,
) (*InformerPool, *ManagedInformer, *mockErrorAwareHandler) {
	t.Helper()
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		map[schema.GroupVersionResource]string{{Version: "v1", Resource: "pods"}: "PodList"},
	)
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	client.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
		startOnce.Do(func() { close(started) })
		<-release
		return true, nil, kubernetes.NewSignInExpiredError()
	})

	pool := NewInformerPool(nil, cm, poolSeamLogger(t))
	pool.testClients.Store(clusterName, client)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	mi, err := pool.GetOrCreate(context.Background(), clusterName, "pods", "default")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("production informer LIST callback did not start")
	}
	handler := newMockErrorAwareHandler()
	mustRegister(t, mi, handler)
	close(release)
	if !waitFor(t, 5*time.Second, func() bool { return handler.getErrorCount() > 0 }) {
		t.Fatal("production sign-in callback did not broadcast the error")
	}
	return pool, mi, handler
}

// TestOnSignInExpired_SilentClusterDoesNotSuspendOrRed pins that a Silent
// cluster (aws eks get-token) hitting the informer-relist sign-in-expiry backstop must
// NOT suspend and must NOT stamp NEEDS_AUTH.
func TestOnSignInExpired_SilentClusterDoesNotSuspendOrRed(t *testing.T) {
	const ctxName = "seam-silent"
	cm := seamClusterManager(t, ctxName, "aws", []string{"eks", "get-token", "--cluster-name", "x"})

	if !cm.IsSilentClass(ctxName) {
		t.Fatalf("precondition: aws eks get-token must classify Silent (IsSilentClass=true)")
	}
	cm.RecordProbeResult(ctxName, nil)
	before, _ := cm.GetCluster(ctxName)
	pool, mi, _ := startProductionSignInExpiredInformer(t, cm, ctxName)
	after, _ := cm.GetCluster(ctxName)

	if pool.IsSuspended(ctxName) || stopChClosed(mi) || cm.IsNeedsAuth(ctxName) ||
		after.Status != before.Status || after.Reason != before.Reason || after.ErrorMessage != before.ErrorMessage {
		t.Fatalf("Silent production callback changed cluster state: before=%+v after=%+v needsAuth=%v suspended=%v stopped=%v",
			before, after, cm.IsNeedsAuth(ctxName), pool.IsSuspended(ctxName), stopChClosed(mi))
	}
}

// TestOnSignInExpired_InteractiveUnknownStillSuspendAndRed is the do-not-weaken
// sentinel: on the SAME seam an Interactive (kubelogin --login=interactive) and an
// Unknown (unrecognized) cluster STILL suspend + record NEEDS_AUTH. Proves the gate
// covers ONLY Silent.
func TestOnSignInExpired_InteractiveUnknownStillSuspendAndRed(t *testing.T) {
	cases := []struct {
		name    string
		command string
		args    []string
	}{
		{"interactive_kubelogin", "kubelogin", []string{"--login=interactive"}},
		{"unknown_plugin", "some-unrecognized-plugin", []string{"get-token"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctxName := "seam-" + tc.name
			cm := seamClusterManager(t, ctxName, tc.command, tc.args)

			if cm.IsSilentClass(ctxName) {
				t.Fatalf("precondition: %s must NOT classify Silent", strings.Join(append([]string{tc.command}, tc.args...), " "))
			}

			cm.RecordProbeResult(ctxName, nil)
			pool, mi, _ := startProductionSignInExpiredInformer(t, cm, ctxName)
			if !waitFor(t, 5*time.Second, func() bool {
				cluster, _ := cm.GetCluster(ctxName)
				return pool.IsSuspended(ctxName) && stopChClosed(mi) &&
					cluster.Reason == pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH
			}) {
				cluster, _ := cm.GetCluster(ctxName)
				t.Fatalf("%s production callback did not suspend and project NEEDS_AUTH: cluster=%+v suspended=%v stopped=%v",
					tc.name, cluster, pool.IsSuspended(ctxName), stopChClosed(mi))
			}
		})
	}
}

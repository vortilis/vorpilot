// pool_informer_longlived_test.go — augmented coverage for the long-lived transport profile.
//
// buildSharedInformer (pool_informer.go) has two arms for obtaining the dynamic client:
// a testClients arm every existing informer test takes, and the PRODUCTION arm that
// resolves the rest.Config through the long-lived transport profile.
// The production arm was uncovered — no test in this package had ever reached it, so
// the one call site that matters here was verified only by grep and by the entry-point
// case in internal/kubernetes.
//
// This closes that: a real *kubernetes.ClusterManager over a real kubeconfig, NO test
// client registered, so buildSharedInformer must go through the long-lived config
// builder and construct the dynamic client for real. It stays hermetic because
// buildSharedInformer only CONSTRUCTS — the ListWatch closures are lazy and the
// informer is never started, so nothing dials. "pods" resolves through ParseGVR's
// static fallback tier, without a live Discovery call.
//
// Fixture is a TOKEN kubeconfig on purpose: a file-cert kubeconfig on the long-lived
// profile keeps cert PATHS, and building a transport from it spawns client-go's five
// immortal dynamicCertDialer goroutines (the accepted long-lived cost)
// — real behaviour, but not something to leave running in a unit test. The arm
// under test is identical either way.
package informer

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	clientcmd "k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/kubernetes"
)

// writeSeamTokenKubeconfig writes a single-context token kubeconfig (no exec, no client
// certificate) and points $KUBECONFIG at it. Sibling of writeSeamExecKubeconfig.
func writeSeamTokenKubeconfig(t *testing.T, contextName string) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[contextName] = &clientcmdapi.Cluster{
		Server:                "https://10.255.255.1:443",
		InsecureSkipTLSVerify: true,
	}
	cfg.AuthInfos[contextName] = &clientcmdapi.AuthInfo{Token: "static-bearer-token"}
	cfg.Contexts[contextName] = &clientcmdapi.Context{Cluster: contextName, AuthInfo: contextName}
	cfg.CurrentContext = contextName

	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		t.Fatalf("WriteToFile: %v", err)
	}
	t.Setenv("KUBECONFIG", path)
	return path
}

// seamLongLivedPool builds a real ClusterManager over a token kubeconfig plus an
// InformerPool wired to it, with NO test client registered — so buildSharedInformer is
// forced down the production long-lived arm.
func seamLongLivedPool(t *testing.T, ctxName string) *InformerPool {
	t.Helper()
	writeSeamTokenKubeconfig(t, ctxName)

	logger := poolSeamLogger(t)
	cm, err := kubernetes.NewClusterManager(nil, logger)
	if err != nil {
		t.Fatalf("NewClusterManager: %v", err)
	}
	t.Cleanup(func() { _ = cm.Stop() }) // stop the ExecReaper started at construction
	if err := cm.RefreshConfig(); err != nil {
		t.Fatalf("RefreshConfig: %v", err)
	}

	pool := NewInformerPool(nil, cm, logger)
	t.Cleanup(pool.cancel)
	return pool
}

// TestBuildSharedInformer_ProductionArmUsesLongLivedConfig drives the production
// (non-testClient) arm of buildSharedInformer end to end and requires it to succeed.
// A regression that broke the long-lived builder for the informer — a wrong profile
// argument, a dropped error wrap, a nil rest.Config — surfaces here as a failure at the
// actual production call site.
func TestBuildSharedInformer_ProductionArmUsesLongLivedConfig(t *testing.T) {
	const ctxName = "longlived-informer"
	pool := seamLongLivedPool(t, ctxName)

	const key = "longlived-informer/pods//"
	mi := &ManagedInformer{key: key}

	informer, stopCh, closeIdle, err := pool.buildSharedInformer(context.Background(), mi, ctxName, "pods", "", "", key)
	if err != nil {
		t.Fatalf("buildSharedInformer via the production long-lived arm: %v", err)
	}
	if closeIdle != nil {
		defer closeIdle()
	}
	if informer == nil {
		t.Fatal("buildSharedInformer returned a nil informer")
	}
	if stopCh == nil {
		t.Fatal("buildSharedInformer must return a fresh stopCh")
	}
	select {
	case <-stopCh:
		t.Fatal("the returned stopCh must be OPEN — the caller owns closing it")
	default:
	}

	// A successful production build publishes one immutable error generation.
	// Its callbacks live in per-request classified errors rather than mutable mi
	// fields, so an old LIST cannot race a revive-time callback rewrite.
	if got := mi.errorGeneration.Load(); got != 1 {
		t.Fatalf("error generation = %d, want 1 after successful build", got)
	}
}

// TestBuildSharedInformer_LongLivedConfigErrorIsWrapped is the other arm of the same
// call site: when the long-lived config build fails, buildSharedInformer must abort with
// the wrapped error and publish NOTHING. Driven by asking for a cluster that is not in
// the kubeconfig, which is the config builder's own not-found path.
func TestBuildSharedInformer_LongLivedConfigErrorIsWrapped(t *testing.T) {
	pool := seamLongLivedPool(t, "longlived-informer-err")

	const key = "absent/pods//"
	mi := &ManagedInformer{key: key}

	informer, stopCh, closeIdle, err := pool.buildSharedInformer(context.Background(), mi, "absent-cluster", "pods", "", "", key)
	if err == nil {
		t.Fatal("a failed long-lived config build must fail buildSharedInformer")
	}
	if !strings.Contains(err.Error(), "failed to get rest config for cluster absent-cluster") {
		t.Fatalf("error must name the cluster and the failing step, got: %v", err)
	}
	if informer != nil || stopCh != nil || closeIdle != nil {
		t.Fatal("nothing may be published when the config build fails")
	}
}

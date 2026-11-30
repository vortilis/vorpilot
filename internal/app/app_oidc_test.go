// app_oidc_test.go verifies the application-level guard gate (the
// guard itself — verifier, session registry — and its settings are the
// extension's, tested there):
//   - the predicate of the effective licensed standalone mode;
//   - the free core refuses that mode before anything is allocated, naming
//     the way out (Server CE: licensing off);
//   - a failed construction leaves a caller-owned ClusterManager running.
package app

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"go.uber.org/goleak"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestAuthenticationRequired_EffectiveDeploymentGate(t *testing.T) {
	tests := []struct {
		name      string
		embedded  bool
		licensing bool
		want      bool
	}{
		{name: "embedded", embedded: true, licensing: true},
		{name: "server_CE_licensing_disabled"},
		{name: "licensed_server", licensing: true, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := &config.Config{Embedded: test.embedded}
			cfg.LicensingRequired = test.licensing
			if got := AuthenticationRequired(cfg); got != test.want {
				t.Fatalf("AuthenticationRequired() = %v, want %v", got, test.want)
			}
		})
	}
	if AuthenticationRequired(nil) {
		t.Fatal("nil config requires the guard")
	}
}

// The free core refuses a licensed standalone Scout before anything is built:
// it has no guard to run.
func TestNewWithConfig_FreeCoreRefusesTheOIDCGuard(t *testing.T) {
	cfg, cm := newOIDCAppFixture(t)
	baseline := goleak.IgnoreCurrent()
	application, err := NewWithConfig(cfg, cm)
	if application != nil {
		t.Cleanup(func() { _ = application.Shutdown() })
		t.Fatal("the free core built a licensed standalone App")
	}
	if !errors.Is(err, errOIDCGuardNotInBuild) {
		t.Fatalf("NewWithConfig error = %v, want the OIDC guard refusal", err)
	}
	goleak.VerifyNone(t, baseline)
}

// New is the free core: a licensed standalone environment is refused before
// anything is allocated.
func TestNew_FreeCoreRefusesTheOIDCGuardBeforeAllocation(t *testing.T) {
	kubeconfig := t.TempDir() + "/kubeconfig"
	fixture := []byte("apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\n")
	if err := os.WriteFile(kubeconfig, fixture, 0o600); err != nil {
		t.Fatalf("write isolated kubeconfig: %v", err)
	}
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("SCOUT_LICENSING_REQUIRED", "true")

	baseline := goleak.IgnoreCurrent()
	application, err := New()
	if application != nil {
		t.Cleanup(func() { _ = application.Shutdown() })
		t.Fatal("New returned an App for a licensed standalone environment")
	}
	if !errors.Is(err, errOIDCGuardNotInBuild) {
		t.Fatalf("New error = %v, want the OIDC guard refusal", err)
	}
	goleak.VerifyNone(t, baseline)
}

// The extension is told whether the guard is required: exactly a licensed
// standalone Scout.
func TestPrepareDeps_AuthenticateFollowsTheDeployment(t *testing.T) {
	cfg, cm := newOIDCAppFixture(t)
	refusal := errors.New("stop after Prepare")
	ext := &recordingExtension{prepareErr: refusal}
	if _, err := NewWithConfigAndExtension(cfg, cm, ext); !errors.Is(err, refusal) {
		t.Fatalf("NewWithConfigAndExtension = %v, want the extension's refusal", err)
	}
	if len(ext.prepared) != 1 || !ext.prepared[0].Authenticate {
		t.Fatalf("Prepare deps = %+v, want Authenticate on a licensed standalone Scout", ext.prepared)
	}
}

// A failed construction leaves a caller-owned ClusterManager running: the
// constructor borrows it and must not stop it.
func TestNewWithConfigAndExtension_FailurePreservesCallerClusterManager(t *testing.T) {
	cfg, cm := newOIDCAppFixture(t)
	cfg.Lifecycle.ClusterManager.DebounceInterval = 10 * time.Millisecond
	managerCtx, cancelManager := context.WithCancel(context.Background())
	t.Cleanup(cancelManager)
	if err := cm.Start(managerCtx); err != nil {
		t.Fatalf("start caller-owned ClusterManager: %v", err)
	}
	refusal := errors.New("OIDC provider discovery failed")
	ext := &recordingExtension{prepareErr: refusal, instance: &recordingInstance{runtime: &recordingRuntime{}}}
	if application, err := NewWithConfigAndExtension(cfg, cm, ext); application != nil || !errors.Is(err, refusal) {
		t.Fatalf("NewWithConfigAndExtension = %v, %v; want the extension's refusal", application, err)
	}
	waitForCallerClusterManagerReload(t, cm, os.Getenv("KUBECONFIG"))
}

func waitForCallerClusterManagerReload(t *testing.T, cm *kubernetes.ClusterManager, kubeconfig string) {
	t.Helper()
	updated := []byte(`apiVersion: v1
kind: Config
current-context: preserved-context
clusters:
- name: preserved-cluster
  cluster:
    server: http://127.0.0.1:1
contexts:
- name: preserved-context
  context:
    cluster: preserved-cluster
    user: preserved-user
users:
- name: preserved-user
  user: {}
`)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := os.WriteFile(kubeconfig, updated, 0o600); err != nil {
			t.Fatalf("update isolated kubeconfig: %v", err)
		}
		if _, err := cm.GetCluster("preserved-context"); err == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("caller-owned ClusterManager stopped processing kubeconfig changes after constructor failure")
}

// newOIDCAppFixture is a licensed standalone config (the guard is required)
// with an isolated kubeconfig and a caller-owned ClusterManager.
func newOIDCAppFixture(t *testing.T) (*config.Config, *kubernetes.ClusterManager) {
	t.Helper()
	kubeconfig := t.TempDir() + "/kubeconfig"
	fixture := []byte("apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\n")
	if err := os.WriteFile(kubeconfig, fixture, 0o600); err != nil {
		t.Fatalf("write isolated kubeconfig: %v", err)
	}
	t.Setenv("KUBECONFIG", kubeconfig)

	cfg := loadTestConfig(t)
	cfg.Embedded = false
	cfg.Debug.Enabled = false
	cfg.Metrics.Enabled = false
	cfg.LicensingRequired = true

	log, err := logpkg.New(&logpkg.Config{Level: logpkg.LevelError, Format: "text", Output: os.DevNull})
	if err != nil {
		t.Fatalf("create fixture logger: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	cm, err := kubernetes.NewClusterManager(&cfg.Lifecycle.ClusterManager, log)
	if err != nil {
		t.Fatalf("create fixture ClusterManager: %v", err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	return cfg, cm
}

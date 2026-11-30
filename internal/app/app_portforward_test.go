// app_portforward_test.go verifies the remote port-forward slot of an App:
// the free core leaves remote port-forward disabled, a
// PortForwardProvider gets the App's dependencies (readiness on the health
// server, else the debug server; the metrics registry only with metrics on) and its runtime is started
// and stopped where the App's lifecycle says — plus the process roles: an App
// for the main Scout and for a role the extension claims (AppRoleProvider),
// none for any other, never embedded.
package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	coresession "vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/observability/debug"
	"vortilis.com/vorpilot/internal/observability/healthserver"
	"vortilis.com/vorpilot/internal/server"
)

// fakePortForwardRuntime records how the App drives a PortForwardRuntime.
type fakePortForwardRuntime struct {
	mu      sync.Mutex
	started int
	stopped int
	// stopAfterSessions is whether, at the first Stop, the session manager
	// already refused new sessions (SessionManager.Shutdown ran first).
	stopAfterSessions bool
	sessions          *coresession.SessionManager
	// app, when set, lets Start record whether ClusterManager was already up.
	app                    *App
	startedBeforeClusterUp bool
}

func (r *fakePortForwardRuntime) Start(context.Context) <-chan error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.started++
	if r.app != nil {
		r.startedBeforeClusterUp = !r.app.clusterManagerReady.Load()
	}
	return nil
}

func (r *fakePortForwardRuntime) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped++
	if r.stopped == 1 && r.sessions != nil {
		r.stopAfterSessions = errors.Is(r.sessions.Register(newProbeSession()), coresession.ErrShuttingDown)
	}
}

func (r *fakePortForwardRuntime) counts() (started, stopped int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started, r.stopped
}

// newProbeSession is a session that never runs: only Register is asked of it.
func newProbeSession() coresession.Session {
	exec, err := coresession.NewExecSession(context.Background(), &coresession.ExecConfig{
		ClusterName: "probe", Namespace: "default", PodName: "probe", Command: []string{"sh"},
		Clientset: k8sfake.NewSimpleClientset(), RestConfig: &rest.Config{Host: "https://127.0.0.1:6443"},
		SkipExecutorSetup: true,
	})
	if err != nil {
		panic(err)
	}
	return exec
}

// portForwardExtension is an Extension that provides a PortForwardRuntime.
type portForwardExtension struct {
	runtime PortForwardRuntime
	err     error
	deps    []PortForwardDeps
}

func (e *portForwardExtension) Prepare(PrepareDeps) (Instance, error) { return nil, nil }
func (e *portForwardExtension) PortForward(deps PortForwardDeps) (PortForwardRuntime, error) {
	e.deps = append(e.deps, deps)
	if fake, ok := e.runtime.(*fakePortForwardRuntime); ok && fake != nil {
		fake.sessions = deps.Sessions
	}
	return e.runtime, e.err
}

// licensedPortForwardExtension also provides a Licence.
type licensedPortForwardExtension struct {
	portForwardExtension
	licence *testLicence
}

func (e *licensedPortForwardExtension) Licence(LicenceDeps) (Licence, error) { return e.licence, nil }

// extensionRole is a process role the core does not know; an extension may
// claim it (AppRoleProvider).
const extensionRole config.ProcessRole = "extension-role"

// roleExtension claims extensionRole.
type roleExtension struct{ portForwardExtension }

func (*roleExtension) BuildsApp(role config.ProcessRole) bool { return role == extensionRole }

func extensionRoleConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := loadTestConfig(t)
	cfg.LicensingRequired = false
	cfg.Lifecycle.ClusterManager.InitialValidationOnDemand = true
	cfg.ProcessRole = extensionRole
	return cfg
}

// The App is built for the main Scout and for a role the extension claims;
// any other role is not in this build, refused before anything is allocated.
func TestNewWithConfig_RolesNotClaimedAreNotInTheBuild(t *testing.T) {
	for name, ext := range map[string]Extension{
		"free core":               nil,
		"extension not claiming":  &portForwardExtension{runtime: &fakePortForwardRuntime{}},
		"extension claiming none": &roleExtension{portForwardExtension{runtime: &fakePortForwardRuntime{}}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := extensionRoleConfig(t)
			if name == "extension claiming none" {
				cfg.ProcessRole = "another-role"
			}
			_, err := NewWithConfigAndExtension(cfg, newIsolatedClusterManager(t), ext)
			if err == nil || !strings.Contains(err.Error(), "this build runs no such process") {
				t.Fatalf("an unclaimed role = %v, want it refused", err)
			}
		})
	}

	runtime := &fakePortForwardRuntime{}
	application, err := NewWithConfigAndExtension(extensionRoleConfig(t), newIsolatedClusterManager(t), &roleExtension{portForwardExtension{runtime: runtime}})
	if err != nil {
		t.Fatalf("a claimed role: %v", err)
	}
	if err := application.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

// CheckAppRole is what scoutmain asks before loading the config.
func TestCheckAppRole(t *testing.T) {
	claiming := &roleExtension{}
	for role, ok := range map[config.ProcessRole]bool{"": true, config.ProcessRoleDefault: true, extensionRole: true, "tunnel-gatway": false, "another-role": false} {
		if err := CheckAppRole(role, claiming); (err == nil) != ok {
			t.Errorf("%q with a claiming extension: %v", role, err)
		}
	}
	if err := CheckAppRole(extensionRole, nil); err == nil {
		t.Error("the free core accepted an extension's role")
	}
}

// Readiness is the health server when it runs (whether or not the debug server
// does), else the debug server, and a nil interface — not a typed nil — where
// there is neither.
func TestPortForwardDeps_ReadinessPrefersTheHealthServer(t *testing.T) {
	for _, tc := range []struct {
		name       string
		healthPort int
		debug      bool
		want       string // "health", "debug" or ""
	}{
		{"health server, debug off", 18081, false, "health"},
		{"health server, debug on", 18081, true, "health"},
		{"debug server only", 0, true, "debug"},
		{"neither", 0, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := loadTestConfig(t)
			cfg.LicensingRequired = false
			cfg.Debug.Enabled = tc.debug
			cfg.Health.Port = tc.healthPort
			ext := &portForwardExtension{runtime: &fakePortForwardRuntime{}}
			application, err := NewWithConfigAndExtension(cfg, newIsolatedClusterManager(t), ext)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = application.Shutdown() })
			got := ext.deps[0].Readiness
			switch tc.want {
			case "health":
				if _, ok := got.(*healthserver.Server); !ok {
					t.Fatalf("Readiness = %#v, want the health server", got)
				}
			case "debug":
				if _, ok := got.(*debug.DebugServer); !ok {
					t.Fatalf("Readiness = %#v, want the debug server", got)
				}
			default:
				if got != nil {
					t.Fatalf("Readiness = %#v, want nil", got)
				}
			}
		})
	}
}

// Metrics is the process's registry with application metrics on — a
// collector registered there is gathered with the runtime metrics — and an
// untyped nil with them off.
func TestPortForwardDeps_MetricsFollowTheApplicationMetrics(t *testing.T) {
	for name, enabled := range map[string]bool{"metrics on": true, "metrics off": false} {
		t.Run(name, func(t *testing.T) {
			cfg := loadTestConfig(t)
			cfg.LicensingRequired = false
			cfg.Metrics.Enabled = enabled
			ext := &portForwardExtension{runtime: &fakePortForwardRuntime{}}
			application, err := NewWithConfigAndExtension(cfg, newIsolatedClusterManager(t), ext)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = application.Shutdown() })
			metrics := ext.deps[0].Metrics
			if !enabled {
				if metrics != nil {
					t.Fatalf("Metrics = %#v with metrics off, want nil", metrics)
				}
				return
			}
			gatherer, ok := metrics.(prometheus.Gatherer)
			if !ok {
				t.Fatalf("Metrics = %T, want the process's registry", metrics)
			}
			probe := prometheus.NewCounter(prometheus.CounterOpts{Name: "extension_probe_total", Help: "test"})
			if err := metrics.Register(probe); err != nil {
				t.Fatal(err)
			}
			families, err := gatherer.Gather()
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, family := range families {
				names = append(names, family.GetName())
			}
			if !slices.Contains(names, "extension_probe_total") || !slices.Contains(names, "go_goroutines") {
				t.Fatalf("gathered %v, want the extension's collector beside the runtime metrics", names)
			}
		})
	}
}

// The free core's default role has no runtime and does not enable remote
// port-forward.
func TestNewWithConfig_FreeCoreLeavesRemotePortForwardDisabled(t *testing.T) {
	application, err := NewWithConfig(loadTestConfig(t), newIsolatedClusterManager(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown() })
	if application.portForwardRuntime != nil {
		t.Fatalf("the free core built a port-forward runtime: %T", application.portForwardRuntime)
	}
	_, err = application.sessionService.CreatePortForward(context.Background(), &pbv1.PortForwardRequest{
		ClusterName: "c", Namespace: "default", Target: &pbv1.PortForwardRequest_PodName{PodName: "p"},
		ForceMode: pbv1.PortForwardMode_REMOTE,
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("the free core served remote port-forward: %v", err)
	}
}

func TestBuildPortForwardRuntime_RefusesNoRuntimeAndPassesErrors(t *testing.T) {
	deps := PortForwardDeps{Config: DefaultConfig()}
	for name, ext := range map[string]*portForwardExtension{
		"nil runtime": {},
		"typed nil":   {runtime: (*fakePortForwardRuntime)(nil)},
	} {
		if got, err := buildPortForwardRuntime(ext, deps); err == nil {
			t.Errorf("%s: buildPortForwardRuntime = %v, want an error", name, got)
		}
	}
	refused := errors.New("refused")
	if _, err := buildPortForwardRuntime(&portForwardExtension{err: refused}, deps); !errors.Is(err, refused) {
		t.Fatalf("provider error = %v, want %v", err, refused)
	}
	if got, err := buildPortForwardRuntime(nil, deps); got != nil || err != nil {
		t.Fatalf("without a provider = %v, %v; want nothing", got, err)
	}
}

func TestNewWithConfigAndExtension_PortForwardRuntimeLifecycle(t *testing.T) {
	cfg := DefaultConfig()
	cfg.LicensingRequired = false
	cfg.Lifecycle.ClusterManager.InitialValidationOnDemand = true
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", 0
	runtime := &fakePortForwardRuntime{}
	ext := &portForwardExtension{runtime: runtime}
	application, err := NewWithConfigAndExtension(cfg, newIsolatedClusterManager(t), ext)
	if err != nil {
		t.Fatal(err)
	}
	if len(ext.deps) != 1 {
		t.Fatalf("PortForward calls = %d, want 1", len(ext.deps))
	}
	deps := ext.deps[0]
	if deps.Config != cfg || deps.Sessions != application.sessionManager || deps.SessionService != application.sessionService ||
		deps.Log == nil || deps.Licence != nil || deps.ClusterManagerReady == nil {
		t.Fatalf("PortForwardDeps = %+v, want the App's config, sessions, session service, logger and ClusterManager state, no licence", deps)
	}
	if deps.ClusterManagerReady() {
		t.Fatal("ClusterManager reported ready before Run")
	}
	if application.portForwardRuntime != PortForwardRuntime(runtime) {
		t.Fatal("the App does not hold the provider's runtime")
	}
	runtime.mu.Lock()
	runtime.app = application
	runtime.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- application.RunWithContext(ctx) }()
	waitAppCondition(t, application.clusterManagerReady.Load, "cluster manager startup")
	runtime.mu.Lock()
	beforeCluster := runtime.startedBeforeClusterUp
	runtime.mu.Unlock()
	if started, _ := runtime.counts(); started != 1 || !beforeCluster {
		t.Fatalf("runtime started %d times (before ClusterManager: %v), want once before it", started, beforeCluster)
	}
	if !deps.ClusterManagerReady() {
		t.Fatal("the runtime's ClusterManagerReady does not follow the App")
	}
	cancel()
	if err := <-runDone; err != nil {
		t.Fatalf("RunWithContext: %v", err)
	}
	if err := application.Shutdown(); err != nil {
		t.Fatal(err)
	}
	// The first Stop must already find the sessions shut down: an earlier one
	// would close the authority client before remote sessions release leases.
	if _, stopped := runtime.counts(); stopped != 1 || !runtime.stopAfterSessions {
		t.Fatalf("runtime stopped %d times (first after the sessions: %v), want once after SessionManager.Shutdown",
			stopped, runtime.stopAfterSessions)
	}
}

// failingWireExtension's instance fails Wire, after the runtime was built.
type failingWireExtension struct{ portForwardExtension }

type failingWireInstance struct{}

func (failingWireInstance) StartsClusterManager() bool { return false }
func (failingWireInstance) Interceptors(server.DeploymentPolicy) server.ExtensionInterceptors {
	return server.ExtensionInterceptors{}
}
func (failingWireInstance) Release() {}
func (failingWireInstance) Wire(Wiring) (Runtime, error) {
	return nil, errors.New("wire refused")
}

func (e *failingWireExtension) Prepare(PrepareDeps) (Instance, error) {
	return failingWireInstance{}, nil
}

// A construction error after the runtime was built releases it: the licence's
// RegisterServices and the extension's Wire.
func TestNewWithConfigAndExtension_ConstructionErrorStopsTheRuntime(t *testing.T) {
	for name, build := range map[string]func(*fakePortForwardRuntime) Extension{
		"RegisterServices": func(runtime *fakePortForwardRuntime) Extension {
			return &licensedPortForwardExtension{
				portForwardExtension: portForwardExtension{runtime: runtime},
				licence:              &testLicence{registerErr: errors.New("register refused")},
			}
		},
		"Wire": func(runtime *fakePortForwardRuntime) Extension {
			return &failingWireExtension{portForwardExtension{runtime: runtime}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			runtime := &fakePortForwardRuntime{}
			if _, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), build(runtime)); err == nil {
				t.Fatalf("a %s error must stop the App's construction", name)
			}
			if _, stopped := runtime.counts(); stopped != 1 {
				t.Fatalf("runtime stopped %d times after a %s error, want 1", stopped, name)
			}
		})
	}
}

func TestEmbeddedConstructorsRejectDedicatedRolesBeforeResources(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ProcessRole = extensionRole
	if _, err := NewEmbedded(cfg, nil); err == nil || !strings.Contains(err.Error(), "cannot run in embedded mode") {
		t.Fatalf("NewEmbedded error = %v", err)
	}
	cfg = DefaultConfig()
	cfg.ProcessRole = extensionRole
	if _, err := NewEmbeddedWithConfig(cfg); err == nil || !strings.Contains(err.Error(), "cannot run in embedded mode") {
		t.Fatalf("NewEmbeddedWithConfig error = %v", err)
	}
	cfg = DefaultConfig()
	cfg.Embedded = true
	cfg.ProcessRole = extensionRole
	if _, err := NewWithConfig(cfg, nil); err == nil || !strings.Contains(err.Error(), "cannot run in embedded mode") {
		t.Fatalf("NewWithConfig nil manager error = %v", err)
	}
	defaultCfg := DefaultConfig()
	if _, err := NewWithConfig(defaultCfg, nil); err == nil || err.Error() != "cluster manager is required" {
		t.Fatalf("default role behavior regressed: %v", err)
	}
}

func TestEmbeddedConstructorsRejectADedicatedRole(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ProcessRole = "extension-process"
	if _, err := NewEmbedded(cfg, nil); err == nil || !strings.Contains(err.Error(), "cannot run in embedded mode") {
		t.Fatalf("NewEmbedded error = %v", err)
	}
	cfg = DefaultConfig()
	cfg.ProcessRole = "extension-process"
	if _, err := NewEmbeddedWithConfig(cfg); err == nil || !strings.Contains(err.Error(), "cannot run in embedded mode") {
		t.Fatalf("NewEmbeddedWithConfig error = %v", err)
	}
}

func TestApp_ServerCEAndEmbeddedStartStopRegression(t *testing.T) {
	for _, test := range []struct {
		name     string
		embedded bool
	}{
		{name: "server CE (unlicensed standalone)"},
		{name: "embedded", embedded: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.LicensingRequired = false
			cfg.Lifecycle.ClusterManager.InitialValidationOnDemand = true
			cfg.Server.Host = "127.0.0.1"
			cfg.Server.Port = 0
			var application *App
			var err error
			if test.embedded {
				application, err = NewEmbeddedWithConfig(cfg)
			} else {
				log := newTestLogger(t)
				t.Cleanup(func() { _ = log.Close() })
				application, err = NewWithConfig(cfg, newTestClusterManager(t, log, cfg))
			}
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			runDone := make(chan error, 1)
			go func() { runDone <- application.RunWithContext(ctx) }()
			waitAppCondition(t, application.clusterManagerReady.Load, "cluster manager startup")
			cancel()
			select {
			case err := <-runDone:
				if err != nil {
					t.Fatalf("RunWithContext: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("App did not stop after context cancellation")
			}
			if err := application.Shutdown(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func waitAppCondition(t *testing.T, condition func() bool, name string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", name)
}

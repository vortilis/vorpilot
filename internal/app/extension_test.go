// extension_test.go covers the core side of the extension point:
//   - the free core (no extension) installs no visibility gate and registers
//     none of an extension's services (cluster visibility, kube access, remote
//     cluster enrollment admin, hub admin), on every construction path;
//   - with an extension, NewWithConfigAndExtension calls Prepare once before
//     anything runs (its refusal leaves no goroutine), Interceptors once, Wire
//     with the built services, keeps the runtime, and Shutdown stops it before
//     the sessions shut down and closes it after them; a construction error
//     after Prepare releases the instance;
//   - the free core's refusals (OIDC guard, a process it does not run) and the check of what an
//     instance must bring (the guard, nothing else); ClusterManager
//     is not started by the core where the instance starts it itself.
//
// What an extension builds behind these calls (catalog, remote clusters, the viewer
// choice) is covered by the extension's own tests.
package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.uber.org/goleak"
	"google.golang.org/grpc"

	"vortilis.com/vorpilot/internal/config"
	coresession "vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/server"
)

// extensionServiceProbe stands in for a service an extension declares and
// registers itself: the core has no description of it, only its name. The
// registration succeeds only if no service of that name is registered yet.
func extensionServiceProbe(name string) (*grpc.ServiceDesc, any) {
	return &grpc.ServiceDesc{ServiceName: name, HandlerType: (*any)(nil)}, &struct{}{}
}

func TestNewWithConfig_FreeCoreHasNoGateAndNoSEServices(t *testing.T) {
	for name, mutate := range map[string]func(*config.Config){
		"Server CE (licensing off)": func(c *config.Config) { c.LicensingRequired = false },
		"Desktop (embedded)":        func(c *config.Config) { c.Embedded = true },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := loadTestConfig(t)
			mutate(cfg)
			cm := newIsolatedClusterManager(t)
			application, err := NewWithConfig(cfg, cm)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = application.Shutdown() })
			if application.extension != nil {
				t.Fatal("the free core runs no extension")
			}
			ctx := identity.ContextWithIdentity(context.Background(), "dev@example.com", []string{"dev"})
			if err := cm.CheckAccess(ctx, "remote-3f2b9c1e"); err != nil {
				t.Fatalf("no gate may be installed: %v", err)
			}
			// No license, no entitlement: the free core never impersonates the
			// identity in ctx.
			if key := cm.CallerKey(ctx); key != "" {
				t.Fatalf("the free core acts as the caller: key %q", key)
			}
			// Registering succeeds only because nothing registered them before.
			for _, name := range []string{
				"scout.v1.ClusterVisibilityService",
				"scout.v1.KubeAccessService",
				"scout.v1.AgentEnrollmentAdminService",
				"scout.v1.HubAdminService",
			} {
				desc, impl := extensionServiceProbe(name)
				if err := application.server.RegisterService(desc, impl); err != nil {
					t.Fatalf("%s must not be registered in the free core: %v", desc.ServiceName, err)
				}
			}
		})
	}
}

// TestRequireExtensionParts_NothingAskedNothingRefused: an unlicensed main Scout
// asks for no part of an extension, with one or without (a role no extension
// claims: app_portforward_test.go).
func TestRequireExtensionParts_NothingAskedNothingRefused(t *testing.T) {
	cfg := &config.Config{ProcessRole: config.ProcessRoleDefault}
	if err := requireExtensionParts(cfg, nil); err != nil {
		t.Fatalf("free core: %v", err)
	}
	if err := requireExtensionParts(cfg, &recordingExtension{}); err != nil {
		t.Fatalf("with an extension: %v", err)
	}
}

// TestNewWithConfigAndExtension_PrepareRefusalLeavesNothingRunning: Prepare
// runs before the license, the pools and the services, so the
// extension's refusal (e.g. an invalid catalog or visibility config) leaves no
// goroutine behind and Wire is never reached.
func TestNewWithConfigAndExtension_PrepareRefusalLeavesNothingRunning(t *testing.T) {
	cfg := loadTestConfig(t)
	cm := newIsolatedClusterManager(t)
	refusal := errors.New("invalid catalog config")
	ext := &recordingExtension{prepareErr: refusal, instance: &recordingInstance{runtime: &recordingRuntime{}}}
	baseline := goleak.IgnoreCurrent()
	application, err := NewWithConfigAndExtension(cfg, cm, ext)
	if application != nil {
		t.Cleanup(func() { _ = application.Shutdown() })
		t.Fatal("an App was built despite the extension's refusal")
	}
	if !errors.Is(err, refusal) {
		t.Fatalf("error = %v, want the extension's refusal", err)
	}
	goleak.VerifyNone(t, baseline)
	if len(ext.instance.wired) != 0 {
		t.Fatal("Wire must not run after a refused Prepare")
	}
}

// recordingExtension records the extension calls of an App.
type recordingExtension struct {
	prepared   []PrepareDeps
	prepareErr error
	instance   *recordingInstance
}

func (e *recordingExtension) Prepare(deps PrepareDeps) (Instance, error) {
	e.prepared = append(e.prepared, deps)
	if e.prepareErr != nil {
		return nil, e.prepareErr
	}
	return e.instance, nil
}

type recordingInstance struct {
	wired         []Wiring
	runtime       *recordingRuntime
	wireErr       error
	startsCluster bool
	links         server.ExtensionInterceptors
	policies      []server.DeploymentPolicy // what Interceptors was asked with
	released      int
}

func (i *recordingInstance) StartsClusterManager() bool { return i.startsCluster }

func (i *recordingInstance) Interceptors(policy server.DeploymentPolicy) server.ExtensionInterceptors {
	i.policies = append(i.policies, policy)
	return i.links
}

func (i *recordingInstance) Release() { i.released++ }

func (i *recordingInstance) Wire(w Wiring) (Runtime, error) {
	i.wired = append(i.wired, w)
	if i.wireErr != nil {
		return nil, i.wireErr
	}
	i.runtime.sessions = w.Sessions
	return i.runtime, nil
}

// recordingRuntime records its lifecycle calls in order, each with whether
// the App's session manager was already shut down at that moment (it shuts
// down after the extension's Stop and before the gRPC server stops): "stop/live" means
// Stop came before the sessions, "close/shut" that Close came after them.
type recordingRuntime struct {
	calls    []string
	sessions *coresession.SessionManager
}

func (r *recordingRuntime) record(call string) {
	state := "live"
	if r.sessions != nil {
		probe := newProbeSession()
		if err := r.sessions.Register(probe); errors.Is(err, coresession.ErrShuttingDown) {
			state = "shut"
		} else if err == nil {
			_ = r.sessions.Unregister(probe.ID())
		}
	}
	r.calls = append(r.calls, call+"/"+state)
}

func (r *recordingRuntime) Start(context.Context) { r.calls = append(r.calls, "start") }
func (r *recordingRuntime) BeginShutdown()        { r.calls = append(r.calls, "begin-shutdown") }
func (r *recordingRuntime) Stop()                 { r.record("stop") }
func (r *recordingRuntime) Close()                { r.record("close") }

// The App runs the metrics, gRPC and debug servers side by side, so it refuses
// a metrics port that collides with either (config.Load checks only that it is
// a port; processes an extension builds itself run neither).
func TestNewWithConfig_RefusesAMetricsPortCollision(t *testing.T) {
	for name, edit := range map[string]func(*config.Config){
		"gRPC port":  func(c *config.Config) { c.Metrics.Port = c.Server.Port },
		"debug port": func(c *config.Config) { c.Debug.Enabled, c.Metrics.Port = true, c.Debug.Port },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := loadTestConfig(t)
			cfg.Server.Port, cfg.Debug.Port = 50999, 50998
			edit(cfg)
			if _, err := NewWithConfig(cfg, newIsolatedClusterManager(t)); err == nil || !strings.Contains(err.Error(), "SCOUT_METRICS_PORT") {
				t.Fatalf("NewWithConfig = %v, want the metrics port refused", err)
			}
		})
	}
}

func TestNewWithConfigAndExtension_PreparesWiresStopsAndCloses(t *testing.T) {
	runtime := &recordingRuntime{}
	ext := &recordingExtension{instance: &recordingInstance{runtime: runtime, startsCluster: true}}
	cfg := loadTestConfig(t)
	application, err := NewWithConfigAndExtension(cfg, newIsolatedClusterManager(t), ext)
	if err != nil {
		t.Fatal(err)
	}
	if len(ext.prepared) != 1 || ext.prepared[0].Config != cfg {
		t.Fatalf("Prepare calls = %d, want one with the App's config", len(ext.prepared))
	}
	if !application.extensionStartsClusterManager {
		t.Fatal("the instance starts ClusterManager itself, but the App would start it too")
	}
	if !application.clusterManager.AuthMarkRecheckEnabled() {
		t.Fatal("the validator may not run here, but data-path auth marks would not be re-checked")
	}
	wired := ext.instance.wired
	if len(wired) != 1 {
		t.Fatalf("Wire calls = %d, want one", len(wired))
	}
	w := wired[0]
	if w.Registrar == nil || w.ClusterManager == nil || w.SessionService == nil ||
		w.ClusterService == nil || w.DiscoveryService == nil || w.ClientPool == nil || w.InformerPool == nil ||
		w.ExposeConfig == nil {
		t.Fatalf("Wire got %+v, want the services, the pools, the registrar and the config seam", w)
	}
	// The seam is the App's runtime config (SystemService): a key the core
	// exposes itself is refused, a new one is taken.
	if err := w.ExposeConfig("SCOUT_PROCESS_ROLE", "extension"); err == nil {
		t.Fatal("ExposeConfig overrode a key the core exposes")
	}
	if err := w.ExposeConfig("SCOUT_EXTENSION_ENABLED", "true"); err != nil {
		t.Fatalf("ExposeConfig refused a new key: %v", err)
	}
	if application.extension != runtime {
		t.Fatal("the App must keep the extension's runtime")
	}
	if err := application.Shutdown(); err != nil {
		t.Fatal(err)
	}
	// Stop first in Shutdown, before the sessions shut down; Close after them —
	// after the gRPC server drained, never inside the Stop phase.
	if got := runtime.calls; len(got) != 2 || got[0] != "stop/live" || got[1] != "close/shut" {
		t.Fatalf("runtime calls on Shutdown = %v, want [stop/live close/shut] (Start is Run's)", got)
	}
	if len(ext.instance.policies) != 1 {
		t.Fatalf("Interceptors calls = %d, want one", len(ext.instance.policies))
	}
	if ext.instance.released != 0 {
		t.Fatal("Release after a successful Wire: the Runtime owns the instance")
	}
}

// TestNewWithConfigAndExtension_ReleasesTheInstanceOnConstructionErrors:
// any construction error after Prepare — the instance missing
// what the deployment requires, Wire's own error — releases what Prepare
// built, once.
func TestNewWithConfigAndExtension_ReleasesTheInstanceOnConstructionErrors(t *testing.T) {
	wireRefused, registerRefused := errors.New("wire refused"), errors.New("register refused")
	for name, tc := range map[string]struct {
		ext     func(*recordingInstance) Extension
		wantErr error
	}{
		"Wire fails": {
			ext: func(i *recordingInstance) Extension {
				i.wireErr = wireRefused
				return &recordingExtension{instance: i}
			},
			wantErr: wireRefused,
		},
		"the license refuses to register": {
			ext: func(i *recordingInstance) Extension {
				return &licensedRecordingExtension{
					recordingExtension: &recordingExtension{instance: i},
					license:            &testLicense{registerErr: registerRefused},
				}
			},
			wantErr: registerRefused,
		},
	} {
		t.Run(name, func(t *testing.T) {
			instance := &recordingInstance{runtime: &recordingRuntime{}}
			application, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), tc.ext(instance))
			if application != nil {
				t.Cleanup(func() { _ = application.Shutdown() })
				t.Fatal("an App was built despite the error")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if instance.released != 1 {
				t.Fatalf("Release calls = %d, want 1", instance.released)
			}
		})
	}
}

// licensedRecordingExtension is a recordingExtension that also provides a
// license.
type licensedRecordingExtension struct {
	*recordingExtension
	license License
}

func (e *licensedRecordingExtension) License(LicenseDeps) (License, error) { return e.license, nil }

// TestNotInBuild_Checks pins the free core's refusals and the checks of an
// extension's instance.
func TestNotInBuild_Checks(t *testing.T) {
	licensed := &config.Config{ProcessRole: config.ProcessRoleDefault, LicensingRequired: true}
	if err := requireExtensionParts(licensed, nil); !errors.Is(err, errOIDCGuardNotInBuild) ||
		!strings.Contains(err.Error(), "SCOUT_LICENSING_REQUIRED=false") || strings.Contains(err.Error(), "SCOUT_CE") {
		t.Fatalf("licensed standalone without an extension: %v, want the OIDC refusal naming the way out", err)
	}
	for name, cfg := range map[string]*config.Config{
		"embedded":                          {ProcessRole: config.ProcessRoleDefault, Embedded: true, LicensingRequired: true},
		"unlicensed standalone (Server CE)": {ProcessRole: config.ProcessRoleDefault},
	} {
		if err := requireExtensionParts(cfg, nil); err != nil {
			t.Errorf("%s in the free core: %v", name, err)
		}
	}
	both := &config.Config{ProcessRole: "unclaimed-role", LicensingRequired: true}
	if err := requireExtensionParts(both, nil); !errors.Is(err, errOIDCGuardNotInBuild) ||
		!strings.Contains(err.Error(), "this build runs no such process") {
		t.Fatalf("one error must name every missing part: %v", err)
	}
	if err := requireExtensionParts(licensed, &recordingExtension{}); err != nil {
		t.Fatalf("with an extension: %v", err)
	}

	main := &config.Config{ProcessRole: config.ProcessRoleDefault}
	// Without a required guard the core asks nothing of an instance: how the
	// extension's replicas share the work is its own decision.
	ext := &recordingExtension{}
	for name, tc := range map[string]struct {
		ext      Extension
		instance Instance
	}{
		"free core (Server CE in a cluster)": {nil, nil},
		"an extension without an instance":   {ext, nil},
		"an extension with an instance":      {ext, &recordingInstance{}},
	} {
		if err := requireInstanceParts(main, tc.ext, tc.instance); err != nil {
			t.Errorf("%s without a required guard: %v", name, err)
		}
	}
	if err := requireInstanceParts(licensed, ext, nil); !errors.Is(err, errExtensionMissedAuthentication) {
		t.Fatalf("no instance with an OIDC guard: %v", err)
	}
	if err := requireInstanceParts(licensed, ext, &recordingInstance{}); err != nil {
		t.Fatalf("an instance with an OIDC guard: %v (its links are requireAuthentication's)", err)
	}

	if err := requireAuthentication(licensed, server.ExtensionInterceptors{}); !errors.Is(err, errExtensionMissedAuthentication) {
		t.Fatalf("no auth links with an OIDC guard: %v", err)
	}
	if err := requireAuthentication(main, server.ExtensionInterceptors{}); err != nil {
		t.Fatalf("no guard required: %v", err)
	}
}

// TestApp_ClusterManagerTheExtensionStartsIsNotStartedByTheCore: where the
// instance starts ClusterManager itself, the core never starts it directly.
func TestApp_ClusterManagerTheExtensionStartsIsNotStartedByTheCore(t *testing.T) {
	application := &App{config: &config.Config{}, extensionStartsClusterManager: true, logger: newTestLogger(t),
		clusterManager: newIsolatedClusterManager(t)}
	if err := application.startClusterManager(context.Background()); err != nil {
		t.Fatal(err)
	}
	if application.clusterManager.Started() {
		t.Fatal("the core started ClusterManager the extension starts itself")
	}
}

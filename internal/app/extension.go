// extension.go declares the extension point through which a closed extension
// wires its parts into a Scout process: the OIDC guard and
// its session registry and stream gate, how its replicas share the work, and
// whatever else it attaches to the core's services. The licence comes through the optional
// LicenceProvider (licence.go), remote port-forward's control plane
// through the optional PortForwardProvider (app_portforward.go), the
// roles that never build an App through the optional RoleRunner, and the roles
// that do through the optional AppRoleProvider.
//
// A binary with an extension passes it to scoutmain.Main explicitly — no
// init() registration, no plugin framework. A nil Extension is the free core:
// one replica and no OIDC guard (a configuration that needs one is refused,
// app_not_in_build.go), ClusterManager started by the core, ClusterService and DiscoveryService read
// ClusterManager without hooks, no visibility gate; the services an extension
// registers are absent (clients get Unimplemented, which the frontend treats
// like "not available").
package app

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/server"
	"vortilis.com/vorpilot/internal/service"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Extension is the closed part a binary wires into a Scout process.
type Extension interface {
	// Prepare is called once per App, right after the config is checked and
	// before the core allocates anything (the licence, the pools, the
	// services). It builds the per-App part of the extension — the OIDC
	// verifier, the session registry, the stream gate and whatever else it runs
	// (nothing started); on error it releases what it built. It returns nil
	// when the extension does not apply to this process (Desktop, Server CE).
	Prepare(deps PrepareDeps) (Instance, error)
}

// RoleRunner is implemented by an Extension that runs process roles of its
// own — roles that never build an App: the extension builds the whole process
// (WireClusterManager and AuthenticationRequired are the core's parts it may
// reuse). scoutmain asks it before anything else, so the role list stays in
// one place. handled=false: not one of the extension's roles.
type RoleRunner interface {
	RunRole(role config.ProcessRole) (handled bool, exitCode int)
}

// AppRoleProvider is implemented by an Extension that brings process roles of
// its own that build an App beside the main Scout. The core builds
// an App for the main Scout and for the roles the extension claims here, and
// refuses any other role; what such a role wires is the extension's business
// (its Prepare, providers and links see the role in the config).
type AppRoleProvider interface {
	BuildsApp(role config.ProcessRole) bool
}

// PrepareDeps is what an Extension may use before the services exist.
// Authenticate is the core's decision (AuthenticationRequired): the guard that
// verifies every caller is required — the instance builds it, with settings
// of its own, and the core checks it did. Everything else the instance runs
// is its own decision, the process's own cluster included: the core builds no
// in-cluster client.
type PrepareDeps struct {
	Config       *config.Config
	Authenticate bool
	Log          *logpkg.Logger
}

// Instance is the part of an Extension that belongs to one App.
//
// The core calls, in order: the licence provider with the Instance in its
// deps, AccessRegistry (when the instance is an AccessRegistryProvider, while
// the pools are built), the port-forward provider, Interceptors (before the
// gRPC server), Wire, then StartsClusterManager (its answer is fixed by
// Prepare). Release is the
// construction-error path: the core calls it when building the App fails
// anywhere after Prepare — Wire's own error included (Wire releases only what
// it built) — and never once Wire returned a Runtime, which then owns
// everything.
type Instance interface {
	// StartsClusterManager reports whether the instance owns ClusterManager's
	// lifecycle in this process (it gets ClusterManager in Wire): it starts it
	// when, and if, it decides to; the core then never starts it directly.
	StartsClusterManager() bool
	// Interceptors returns the instance's links of the public chain — its own
	// before the deployment policy; the OIDC guard, session enforcement and
	// the stream gate after it — for the licence's policy
	// (nil without a licence), and wires what the links need from it (the
	// policy's block tears in-flight streams down). Called once.
	Interceptors(policy server.DeploymentPolicy) server.ExtensionInterceptors
	// Wire attaches the extension once the services and the gRPC server exist,
	// before anything is served: the hooks of ClusterService and
	// DiscoveryService, the registered services, the gates. On error it releases what it built. The returned
	// Runtime (never nil on success) owns the instance from then on.
	Wire(w Wiring) (Runtime, error)
	// Release releases what Prepare built; idempotent.
	Release()
}

// AccessRegistryProvider is implemented by an Instance that builds the
// process's access registry — on a deployment whose callers it
// impersonates. The core builds only Desktop's own; it asks the instance
// while it builds the pools, before Wire, and unregisters nothing: a registry
// lives as long as the App.
type AccessRegistryProvider interface {
	// AccessRegistry returns the registry for this process, nil for none.
	AccessRegistry(deps AccessRegistryDeps) *access.Registry
}

// AccessRegistryDeps is what building an access registry uses: the core's
// access settings, the review backend over ClusterManager and the informer
// pool its binding sources live in.
type AccessRegistryDeps struct {
	Config  access.Config
	Backend kubernetes.AccessBackend
	Pool    *informer.InformerPool
	Log     *logpkg.Logger
}

// Wiring is what Wire attaches to. AccessRegistry is Desktop's, or the one the
// instance built (AccessRegistryProvider), nil elsewhere — an extension's
// credential lifecycle forgets and resets remote clusters' scopes in it.
type Wiring struct {
	Config           *config.Config
	ClusterManager   *kubernetes.ClusterManager
	ClientPool       *kubernetes.ClientPool
	InformerPool     *informer.InformerPool
	AccessRegistry   *access.Registry
	Sessions         *session.SessionManager
	SessionService   *service.SessionService
	ClusterService   *service.ClusterService
	DiscoveryService *service.DiscoveryService
	// HelmService takes the extension's release guards (AddReleaseGuard): the
	// releases an operation must not touch beyond this server's own; and its
	// chart sources (AddHelmSources), read after the configured list.
	HelmService *service.HelmService
	Registrar   Registrar
	// ExposeConfig adds a key to the runtime config GetConfig answers (the UI
	// reads it) for a setting the extension loads itself; it refuses a key
	// already exposed, the core's own included. Call it in Wire only.
	ExposeConfig func(key, value string) error
	// Metrics is the process registry, for the extension's own collectors;
	// nil when the process serves no metrics (SCOUT_METRICS_PORT unset).
	Metrics prometheus.Registerer
	Log     *logpkg.Logger
}

// Registrar is the optional-registration slice of *server.GRPCServer the
// extension and the licence register their services through, before the
// server serves: desc is the service's generated ServiceDesc, impl its
// implementation. It refuses a duplicate, a late registration and an impl
// that does not implement desc (server.GRPCServer.RegisterService).
type Registrar interface {
	RegisterService(desc *grpc.ServiceDesc, impl any) error
}

// Runtime is what an Extension runs for the life of an App:
//   - Start runs after ClusterManager (when the core starts it) and before
//     the licence and the gRPC server — the extension's background work;
//   - BeginShutdown runs once on a standalone Scout's shutdown signal, while
//     everything still serves and before the shutdown delay
//     (SCOUT_SHUTDOWN_DELAY): work this process should hand to another
//     replica goes now, and returns when it has (bounded by the extension);
//   - Stop is the first step of the App's shutdown, before the licence and
//     the session subsystems: it ends the extension's background work and
//     waits for it;
//   - Close runs after the gRPC server drained: what open streams still use.
//
// Start, BeginShutdown, Stop and Close are idempotent; Stop waits for what
// Start started; BeginShutdown, Stop and Close are safe without Start.
type Runtime interface {
	Start(ctx context.Context)
	BeginShutdown()
	Stop()
	Close()
}

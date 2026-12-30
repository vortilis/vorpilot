// se_contract_test.go is the list of core API that only an extension calls.
// Since the extension's packages moved out, nothing in the core's own
// production code uses these: a dead-code pass over the core alone reports
// them as unreachable, and deleting one would break the extension's build, not this
// repository's. Referencing each here makes that deletion fail the core's
// `go vet` and `go test` (not `go build`) with this explanation next to it.
//
// The list holds plain functions, methods of concrete types and constants,
// including the few the extension uses only in its tests (its `make test` would
// break). Seam interfaces the extension implements (app.Extension and its
// optional parts, Registrar, server.DeploymentPolicy, service hooks such as
// ClusterSource) document themselves where they are declared. Remove an entry
// only together with its extension caller; add one when the extension starts
// calling core API the core does not.
package app_test

import (
	"vortilis.com/vorpilot/internal/app"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/internal/service"
)

var _ = []any{
	// The visibility gate and the stream gate of the OIDC guard.
	clusteraccess.Mark,
	clusteraccess.WithStreamScope,
	clusteraccess.OutcomeInvisible,
	clusteraccess.Outcome.Visible,
	clusteraccess.Outcome.Err,
	identity.ContextWithVerifiedToken,
	identity.IssuedAtFromContext,
	identity.AccessTokenFromContext,
	identity.ContextWithVerifiedIdentity, // the extension's tests only

	// Remote clusters: the remote rest.Config, discovery timing, the snapshot
	// the extension installs and invalidation, client invalidation, the
	// visibility gate of informers and clients, the extension's view of the
	// kubeconfig clusters.
	(*kubernetes.ClusterManager).SetRemoteRestConfigProvider,
	(*kubernetes.ClusterManager).ConfigureRemoteDiscovery,
	(*kubernetes.ClusterManager).InstallRemoteDiscovery,
	(*kubernetes.ClusterManager).InvalidateRemoteDiscovery,
	(*kubernetes.ClusterManager).RemoveRemoteDiscoveryCache,
	(*kubernetes.ClusterManager).SetAccessGate,
	(*kubernetes.ClusterManager).GetClusters,
	(*kubernetes.ClusterManager).RegisterOverflowWatcher,
	(*kubernetes.ClientPool).InvalidateCluster,

	// A remote cluster's credential rotation in shared informers.
	(*informer.InformerPool).SwapClusterCredential,
	(*informer.InformerPool).RefreshClusterCredential,
	(*informer.InformerPool).RetryClusterCredential,

	// A Kubernetes API proxy that acts as the caller itself: what a direct
	// cluster's kubeconfig user carries, the config with the cluster's own
	// credential.
	(*kubernetes.ClusterManager).KubeconfigUserAuth,
	(*kubernetes.ClusterManager).RestConfigOwnCredential,

	// How Scout acts as the caller and the server access registry: the
	// extension's caller credential, the server backend it wraps around the
	// core's adapter (whom a client acts as) and the registry its instance
	// builds over its grants (access.GrantSource). The core itself reads whom
	// a client impersonates and the reserved prefix too.
	(*kubernetes.ClusterManager).SetCallerCredential,
	(*kubernetes.ClusterManager).GetCallerClientWithTimeout, // the extension's tests only
	kubernetes.AccessBackend.ClientForWithInfo,
	kubernetes.AuthRequestInfo.ImpersonatedUser,
	identity.KubernetesReservedPrefix,
	access.NewGrantedRegistry,
	// The grants' reads of the pool: a projected cluster-wide informer and
	// whether RBAC refuses its list.
	(*informer.InformerPool).AcquireProjection,
	(*informer.ManagedInformer).RefusedByRBAC,

	// Session fences on credential rotation and visibility loss.
	(*session.SessionManager).ConfigureCredentialSessionCloseTimeout,
	(*session.SessionManager).CredentialSessionCloseTimeout, // the extension's tests only
	(*session.SessionManager).FenceClusterSessions,
	(*session.SessionManager).ReleaseClusterSessionFence,
	(*session.SessionManager).CloseSessionsForClusterBeforeContext,
	(*session.SessionManager).CloseExecSessionsWhere,

	// Hub port-forward: the extension point the extension's remote session
	// manager publishes its sessions through, the Kubernetes connection its
	// multiplexer opens, and the place of its service in SessionService.
	(*session.SessionManager).SetExternalSessions,
	session.FinalizeReasonExtension,
	(*session.SessionManager).PublishExternal,
	(*session.SessionManager).UnpublishExternal,
	(*session.SessionManager).ExternalAdmissionLive,
	(*session.SessionManager).IsExternal,
	(*session.PortForwardSession).OpenConnection,
	(*session.PortForwardConnection).Write,
	(*session.PortForwardConnection).Read,
	(*session.PortForwardConnection).CloseWrite,
	(*session.PortForwardConnection).ErrorStream,
	(*session.PortForwardConnection).Close,
	(*session.PortForwardSession).MarkConnectionStarted,
	(*session.PortForwardSession).MarkConnectionEnded,
	(*session.PortForwardSession).AdoptContext,
	(*session.PortForwardSession).Logger,
	(*session.PortForwardSession).SetRemoteLocalPort,
	(*service.SessionService).SetRemotePortForward,
	service.PortForwardTargets.Sessions,
	service.PortForwardTargets.Logger,
	service.PortForwardTargets.CallerOwner,
	// The sections the extension loads itself: the strict environment reads and
	// the host:port check; the extension's description of the core's settings:
	// the defaults and the loader over a given environment.
	config.ProcessEnv,
	config.EnvSource.String,
	config.EnvSource.Int,
	config.EnvSource.Duration,
	config.EnvSource.Bool,
	config.ValidateHostPort,
	config.Defaults,
	config.LoadFrom, // the extension's tests only

	// The core's parts of a process the extension builds itself (RoleRunner).
	app.WireClusterManager,
	app.AuthenticationRequired,

	// Service setters and stream helpers the extension's wiring calls.
	(*service.ClusterService).SetClusterSource,
	(*service.ClusterService).SetClusterScope,
	(*service.DiscoveryService).SetDiscoveryHook,
	(*service.DiscoveryService).HeartbeatInterval,
	(*service.DiscoveryService).SendDiscoverySnapshot,
	(*service.DiscoveryService).SendDiscoveryHeartbeat,
}

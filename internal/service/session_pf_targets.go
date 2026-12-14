// session_pf_targets.go — PortForwardTargets, the steps of port-forward
// creation and listing the core shares with an extension's remote port-forward
// service: the admission fence before credentials, building the session
// from the request (with the per-connection credential of a remote cluster,
// or of a direct cluster whose client certificate is kept in files),
// the visibility check and its answers, the creator's identity, and the
// session's list entry. Both paths answer a caller the same way through them.
package service

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/client-go/rest"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PortForwardTargets is a view of SessionService for port-forward creation.
type PortForwardTargets struct{ s *SessionService }

// PortForwardTargets returns the shared creation steps of this service.
func (s *SessionService) PortForwardTargets() PortForwardTargets { return PortForwardTargets{s: s} }

// Sessions is the process's session manager.
func (t PortForwardTargets) Sessions() *session.SessionManager { return t.s.sessionManager }

// Logger is the service's logger.
func (t PortForwardTargets) Logger() *logpkg.Logger { return t.s.logger }

// BeginAdmission opens the credential-rotation fence of a remote cluster; it
// must precede credential resolution. nil (a no-op to Release) for a direct
// cluster. The caller releases it once the session is published or dropped.
func (t PortForwardTargets) BeginAdmission(clusterName string) *session.SessionAdmission {
	if !t.s.clusterManager.IsRemoteCluster(clusterName) {
		return nil
	}
	return t.s.sessionManager.BeginSessionAdmission(clusterName)
}

// NewSession builds the port-forward session req asks for, not started. Its
// errors are the RPC's answers: a cluster hidden from the caller or a policy
// not loaded yet as for every cluster call (visibilityNotLoadedStatus).
func (t PortForwardTargets) NewSession(ctx context.Context, req *pbv1.PortForwardRequest, mode session.Mode) (*session.PortForwardSession, error) {
	cfg, err := t.s.newPortForwardConfig(ctx, req, mode)
	if err != nil {
		return nil, visibilityNotLoadedStatus(err, req.ClusterName)
	}
	t.s.logger.TypedInfof(logpkg.LogTypeSession,
		"Creating port-forward session with protocol mode: %s (requested %s)", cfg.Protocol.String(), req.Protocol.String())
	pfs, err := session.NewPortForwardSession(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create port-forward session: %w", err)
	}
	return pfs, nil
}

// CheckAccess is the post-registration visibility re-check: nil, or what the
// gated client build would have answered. A policy change between that build
// and the registration would otherwise leave a session the visibility closure
// ran too early to see; the caller takes the session back.
func (t PortForwardTargets) CheckAccess(ctx context.Context, clusterID string) error {
	refusal := t.s.clusterManager.CheckAccess(ctx, clusterID)
	if refusal == nil {
		return nil
	}
	return visibilityNotLoadedStatus(portForwardClientError(clusterID, refusal), clusterID)
}

// CallerOwner is the caller's verified identity as a session owner.
func (t PortForwardTargets) CallerOwner(ctx context.Context) session.Owner {
	return t.s.callerOwner(ctx)
}

// Matches applies the List request's cluster and namespace filters.
func (t PortForwardTargets) Matches(pfs *session.PortForwardSession, req *pbv1.ListPortForwardSessionsRequest) bool {
	if req.ClusterName != "" && pfs.ClusterName() != req.ClusterName {
		return false
	}
	return req.Namespace == "" || pfs.Namespace() == req.Namespace
}

// SessionInfo is the session's List entry; RemoteState is the caller's to set.
func (t PortForwardTargets) SessionInfo(pfs *session.PortForwardSession) *pbv1.PortForwardSessionInfo {
	sessionInfo := &pbv1.PortForwardSessionInfo{
		SessionId:   pfs.ID(),
		ClusterName: pfs.ClusterName(),
		Namespace:   pfs.Namespace(),
		TargetType:  pfs.TargetType(),
		TargetName:  pfs.TargetName(),
		LocalPort:   pfs.LocalPort(),
		PodPort:     pfs.PodPort(),
		CreatedAt:   timestamppb.New(pfs.CreatedAt()),
		Mode:        string(pfs.Mode()),
	}
	sessionInfo.HealthStatus = string(pfs.HealthStatus())
	if !pfs.LastHealthCheck().IsZero() {
		sessionInfo.LastHealthCheck = timestamppb.New(pfs.LastHealthCheck())
	}
	if !pfs.LastHealthy().IsZero() {
		sessionInfo.LastHealthy = timestamppb.New(pfs.LastHealthy())
	}
	if err := pfs.HealthCheckError(); err != nil {
		sessionInfo.HealthError = err.Error()
	}
	active, total, errors := pfs.ConnectionStats()
	lastSuccess := "never"
	if !pfs.LastSuccessfulConnection().IsZero() {
		lastSuccess = pfs.LastSuccessfulConnection().Format("15:04:05")
	}
	sessionInfo.HealthError = fmt.Sprintf(
		"%s | Connections: active=%d total=%d errors=%d lastSuccess=%s",
		sessionInfo.HealthError, active, total, errors, lastSuccess,
	)
	return sessionInfo
}

func (s *SessionService) newPortForwardConfig(
	ctx context.Context,
	req *pbv1.PortForwardRequest,
	mode session.Mode,
) (*session.PortForwardConfig, error) {
	clientset, err := s.clusterManager.GetCallerClient(ctx, req.ClusterName)
	if err != nil {
		return nil, portForwardClientError(req.ClusterName, err)
	}
	restConfig, err := s.clusterManager.GetExecRestConfig(ctx, req.ClusterName, kubernetes.ExecIntentUser)
	if err != nil {
		return nil, fmt.Errorf("failed to get rest config for cluster %s: %w", req.ClusterName, err)
	}
	credentialMayRotate := s.clusterManager.IsRemoteCluster(req.ClusterName)
	cfg := &session.PortForwardConfig{
		ClusterName:        req.ClusterName,
		Namespace:          req.Namespace,
		LocalPort:          req.LocalPort,
		Mode:               mode,
		Protocol:           req.Protocol,
		Clientset:          clientset,
		RestConfig:         restConfig,
		Context:            ctx,
		IsBackgroundPaused: s.clusterManager.IsBackgroundPaused,
	}
	if mode == session.ModeRemote && credentialMayRotate {
		// Preserve the verified impersonation identity, not the short-lived RPC
		// context or OIDC bearer. Each OPEN resolves its own current credential.
		user := identity.UserFromContext(ctx)
		groups := append([]string(nil), identity.GroupsFromContext(ctx)...)
		clusterName := req.ClusterName
		cfg.ResolveRestConfig = func(connectionCtx context.Context) (*rest.Config, error) {
			identityCtx := identity.ContextWithIdentity(connectionCtx, user, groups)
			return s.clusterManager.GetExecRestConfig(identityCtx, clusterName, kubernetes.ExecIntentUser)
		}
	} else {
		// A direct cluster whose client certificate lives in files: every dial
		// presents the certificate on disk then, so a renewal reaches a session
		// opened before it. nil for any other credential.
		cfg.ResolveRestConfig = s.clusterManager.ClientCertificateRefresher(req.ClusterName, restConfig)
	}
	switch target := req.Target.(type) {
	case *pbv1.PortForwardRequest_PodName:
		cfg.PodName = target.PodName
		cfg.PodPort = req.Port
	case *pbv1.PortForwardRequest_Service:
		cfg.ServiceName = target.Service.ServiceName
		cfg.ServicePort = req.Port
		cfg.ServiceStrategy = portForwardServiceStrategy(target.Service.Strategy)
	default:
		return nil, fmt.Errorf("invalid target: must specify pod_name or service")
	}
	return cfg, nil
}

// portForwardClientError is CreatePortForward's failure to build the cluster
// client — for an absent kubeconfig context, and so for a cluster hidden from
// the caller, the same error.
func portForwardClientError(clusterID string, err error) error {
	return fmt.Errorf("failed to get k8s client for cluster %s: %w", clusterID, err)
}

func portForwardServiceStrategy(strategy pbv1.ServiceTarget_PodSelectionStrategy) session.ServiceStrategy {
	if strategy == pbv1.ServiceTarget_ROUND_ROBIN {
		return session.ServiceStrategyRoundRobin
	}
	return session.ServiceStrategyFirstAvailable
}

// cluster.go implements ClusterService: the cluster list / get / watch RPCs,
// ForceRevalidate and the click-to-connect ProbeCluster. Without hooks every
// RPC reads ClusterManager through the single direct projection
// (kubernetes.DirectClusterInfo / DirectClusterProto); an extension may serve
// list / get / watch from its own cluster list and scope ProbeCluster /
// ForceRevalidate to the caller (cluster_source.go).
package service

import (
	"context"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	clientgo "k8s.io/client-go/kubernetes"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Kicker is a narrow injection point for nudging a per-cluster background
// consumer to refresh immediately. Satisfied by *metrics.MetricsPollerPool
// Kept one-method-wide to avoid a service→core/metrics concrete
// coupling and to stay trivially mockable in tests.
//
// Kick(clusterID) MUST be a harmless no-op when no live consumer holds the
// cluster (the pool's contract).
type Kicker interface {
	Kick(clusterID string)
}

// ClusterService implements the gRPC service for managing clusters.
type ClusterService struct {
	pbv1.UnimplementedClusterServiceServer

	clusterManager    *kubernetes.ClusterManager
	config            *config.ClusterManagerConfig
	heartbeatInterval time.Duration // Interval for heartbeat messages
	logger            *logpkg.Logger

	// kicker nudges the metrics poller to fast-poll on a successful sign-in
	// resume. nil-safe: a nil kicker disables the nudge (no panic).
	kicker Kicker

	// probeGenMu guards probeGen — the per-cluster sign-in generation counter
	// for the supersede guard. Bumped on every ProbeCluster click;
	// a detached probe attempt records its verdict only while its captured gen is
	// still current, so a superseded (killed) attempt's stale UNHEALTHY never wins
	// last-write. Per-cluster (NOT the global periodic validationGen, which would
	// cross-talk with the health-validator pass).
	probeGenMu sync.Mutex
	probeGen   map[string]uint64

	// An extension's hooks (cluster_source.go). Set once by the setters before
	// serving and read-only afterwards; nil = the ClusterManager path.
	source ClusterSource
	scope  ClusterScope
}

// NewClusterService creates a new ClusterService.
func NewClusterService(
	clusterManager *kubernetes.ClusterManager,
	config *config.ClusterManagerConfig,
	heartbeatInterval time.Duration,
	kicker Kicker, // metrics-poller resume nudge (may be nil)
	logger *logpkg.Logger,
) *ClusterService {
	return &ClusterService{
		clusterManager:    clusterManager,
		config:            config,
		heartbeatInterval: heartbeatInterval,
		kicker:            kicker,
		logger:            logger,
		probeGen:          map[string]uint64{},
	}
}

// ListClusters returns the list of available clusters.
func (s *ClusterService) ListClusters(ctx context.Context, req *pbv1.ListClustersRequest) (*pbv1.ListClustersResponse, error) {
	s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("ListClusters request")
	if s.source != nil {
		return s.listFromSource(ctx)
	}

	// Read from the cache (health checks run in the background)
	clusters := s.clusterManager.ListClusters()
	currentContext := s.clusterManager.GetCurrentCluster()

	clusterInfos := make([]*pbv1.ClusterInfo, 0, len(clusters))
	for _, cluster := range clusters {
		// The single direct projection (connectivity overlay included).
		clusterInfos = append(clusterInfos, kubernetes.DirectClusterInfo(cluster, cluster.Context == currentContext))
	}

	validationInProgress, lastValidation := s.clusterManager.GetValidationState()
	response := &pbv1.ListClustersResponse{
		Clusters:             clusterInfos,
		ValidationInProgress: validationInProgress,
	}
	if !lastValidation.IsZero() {
		response.LastValidation = timestamppb.New(lastValidation)
	}
	return response, nil
}

// GetCluster returns information about one cluster.
func (s *ClusterService) GetCluster(ctx context.Context, req *pbv1.GetClusterRequest) (*pbv1.GetClusterResponse, error) {
	if req.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster name is required")
	}
	if s.source != nil {
		return s.getFromSource(ctx, req.Name)
	}

	cluster, exists := s.clusterManager.GetClusterByName(req.Name)
	if !exists {
		return nil, status.Errorf(codes.NotFound, "cluster %q not found", req.Name)
	}
	isActive := cluster.Context == s.clusterManager.GetCurrentCluster()
	return &pbv1.GetClusterResponse{Cluster: kubernetes.DirectClusterInfo(cluster, isActive)}, nil
}

// defaultWatcherBuffer is the default of SCOUT_CLUSTER_WATCHER_BUFFER_SIZE, for
// a service built without the config.
const defaultWatcherBuffer = 100

// watcherBuffer is how many updates a WatchClusters stream may lag behind.
func (s *ClusterService) watcherBuffer() int {
	if s.config == nil || s.config.WatcherBufferSize <= 0 {
		return defaultWatcherBuffer
	}
	return s.config.WatcherBufferSize
}

// WatchClusters streams real-time cluster updates.
func (s *ClusterService) WatchClusters(req *emptypb.Empty, stream pbv1.ClusterService_WatchClustersServer) error {
	ctx := stream.Context()
	s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("Starting WatchClusters stream")
	if s.source != nil {
		return s.watchFromSource(stream)
	}

	// Buffered channel for receiving updates
	updatesCh := make(chan *pbv1.ClusterUpdate, s.watcherBuffer())
	defer close(updatesCh)

	// Register the watcher
	s.clusterManager.RegisterWatcher(updatesCh)
	defer s.clusterManager.UnregisterWatcher(updatesCh)

	// Send the initial snapshot (current state of all clusters)
	clusters := s.clusterManager.ListClusters()
	for _, cluster := range clusters {
		// The same direct projection as the ClusterManager events that
		// follow (connectivity overlay included).
		update := &pbv1.ClusterUpdate{
			Action:  pbv1.ClusterUpdate_ADDED,
			Cluster: kubernetes.DirectClusterProto(cluster),
		}

		if err := stream.Send(update); err != nil {
			s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithError(err).Error("Failed to send initial cluster snapshot")
			return err
		}
	}

	s.logger.TypedWithContext(ctx, logpkg.LogTypeKubernetes).WithField("cluster_count", len(clusters)).Info("Sent initial cluster snapshot")

	// Heartbeat ticker for stream liveness
	heartbeatTicker := time.NewTicker(s.heartbeatInterval)
	defer heartbeatTicker.Stop()

	// Listen for updates from the channel
	for {
		select {
		case <-ctx.Done():
			s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("WatchClusters stream closed by client")
			return ctx.Err()

		case update, ok := <-updatesCh:
			if !ok {
				// Channel closed (ClusterManager stopping)
				s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("WatchClusters stream closed by server")
				return nil
			}

			// Send the update to the client
			if err := stream.Send(update); err != nil {
				s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithError(err).Warn("Failed to send cluster update")
				return err
			}

			s.logger.TypedWithContext(ctx, logpkg.LogTypeKubernetes).WithFields(map[string]any{
				"action":     update.Action.String(),
				"cluster_id": update.Cluster.GetId(),
			}).Debug("Sent cluster update to client")

		case <-heartbeatTicker.C:
			// Send heartbeat to indicate stream is alive
			if err := stream.Send(&pbv1.ClusterUpdate{
				Action: pbv1.ClusterUpdate_HEARTBEAT,
			}); err != nil {
				s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithError(err).Warn("Failed to send heartbeat")
				return err
			}
		}
	}
}

// ForceRevalidate starts a forced health revalidation of clusters.
//
// Non-blocking: validation runs in a separate goroutine.
// Results are delivered through the WatchClusters stream.
//
// Behavior:
//   - cluster_name = "": revalidation of all clusters (gate acquire → goroutine)
//   - cluster_name = "X": revalidation of one cluster (existence check → goroutine)
//   - If validation is already running: validation_triggered=false (all-clusters only)
//   - cluster_name = a key outside kubeconfig: the extension's ClusterScope
//     answers (RevalidateUnknownKey) — it may start a health check of a remote
//     cluster the viewer can see, without revealing membership —
//     clusters_count=0; NotFound without a scope or an answer
//   - cluster_name = "": additionally the scope revalidates what it serves
//     (RevalidateAll); the response is still about the kubeconfig pass
//
// clusters_count counts only kubeconfig clusters (ClusterManager): an
// extension's remote clusters are in nobody's aggregates. With a scope,
// only the kubeconfig clusters the viewer can see; an invisible
// kubeconfig context in cluster_name answers like an absent one, and "policy
// not loaded" is Unavailable (checked before invisibility).
func (s *ClusterService) ForceRevalidate(ctx context.Context, req *pbv1.ForceRevalidateRequest) (*pbv1.ForceRevalidateResponse, error) {
	if req.ClusterName != "" {
		return s.forceRevalidateSingle(ctx, req.ClusterName)
	}
	visibleCount, err := s.directCountScope(ctx)
	if err != nil {
		return nil, err
	}
	if s.scope != nil {
		s.scope.RevalidateAll(ctx)
	}

	// All clusters — acquire the gate SYNCHRONOUSLY for an exact response
	s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("ForceRevalidate: all clusters")

	// While the FIRST pass is still pending (on-demand hosts only), this call
	// means "start it" rather than "run another one". The distinction matters: the
	// initial pass runs at InitialValidationWorkers and clears the initial-validation
	// flag the ListClusters API reports, so a forced pass is not a substitute for it.
	// Returns false once that pass has happened — every later call is an ordinary
	// force-revalidate and falls through below.
	if kicked, count := s.clusterManager.KickInitialValidation(); kicked {
		s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info(
			"ForceRevalidate: requested the pending initial validation")
		return &pbv1.ForceRevalidateResponse{
			ValidationTriggered: true,
			ClustersCount:       int32(visibleCount(count)),
		}, nil
	}

	triggered, count := s.clusterManager.TryAcquireValidationGate()
	if !triggered {
		s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Debug(
			"ForceRevalidate: validation already in progress, skipped")
		return &pbv1.ForceRevalidateResponse{
			ValidationTriggered: false,
			ClustersCount:       0,
		}, nil
	}

	// Gate acquired — run validation in a goroutine.
	// RunValidationAll does the validation and RELEASES the gate (defer validatingNow.Store(false))
	go s.clusterManager.RunValidationAll()

	return &pbv1.ForceRevalidateResponse{
		ValidationTriggered: true,
		ClustersCount:       int32(visibleCount(count)),
	}, nil
}

// forceRevalidateSingle revalidates one kubeconfig cluster. The kubeconfig
// lookup comes first (a context of any name is revalidated as usual); a key
// outside kubeconfig gets the scope's answer (RevalidateUnknownKey), NotFound
// without one. A kubeconfig context the caller may not see takes the same
// branches as an absent one — so it also gets the scope's answer.
func (s *ClusterService) forceRevalidateSingle(ctx context.Context, clusterName string) (*pbv1.ForceRevalidateResponse, error) {
	// Check existence BEFORE starting the goroutine (thread-safe: RLock inside)
	_, exists := s.clusterManager.GetClusterByName(clusterName)
	if exists {
		visible, err := s.directVisible(ctx, clusterName)
		if err != nil {
			return nil, err
		}
		exists = visible
	}
	if !exists {
		if s.scope != nil {
			if triggered, ok := s.scope.RevalidateUnknownKey(ctx, clusterName); ok {
				return &pbv1.ForceRevalidateResponse{ValidationTriggered: triggered, ClustersCount: 0}, nil
			}
		}
		return nil, status.Errorf(codes.NotFound, "cluster %q not found", clusterName)
	}

	s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithField(
		"cluster_name", clusterName,
	).Info("ForceRevalidate: single cluster")

	go s.clusterManager.TriggerSingleValidation(clusterName)

	return &pbv1.ForceRevalidateResponse{
		ValidationTriggered: true,
		ClustersCount:       1,
	}, nil
}

// probeClusterTimeout is the post-sign-in API-GET budget added ON TOP of the
// interactive sign-in budget for the async click-to-connect probe.
// It is NOT the whole-probe deadline: restConfig.Timeout bounds the ENTIRE request
// — getCreds (the browser sign-in, which takes minutes) PLUS the API GET. Sizing
// the request at just 5s let a slow sign-in's getCreds SUCCEED (token cached) but
// expired the request deadline before the GET → a false UNHEALTHY after login. So
// runProbeAttempt sizes the client at InteractiveSignInTimeout()+probeClusterTimeout:
// the sign-in is engine-bounded, and this 5s is the guaranteed budget for the GET
// on top. (Originally a fail-fast budget; repurposed once the probe became
// interactive + async.)
const probeClusterTimeout = 5 * time.Second

// ProbeCluster performs an explicit, user-initiated probe of a single cluster
// (typically CLUSTER_STATUS_UNVERIFIED) — the click-to-connect handler.
//
// Responsive sign-in: the exec credential plugin may block for
// MINUTES on a browser sign-in (kubelogin / oidc-login), so the probe runs OFF
// the RPC. The handler (1) returns green immediately for an already-HEALTHY
// cluster (no plugin spawn); (2) bumps the per-cluster sign-in generation;
// (3) SIGKILLs ALL in-flight launches for the cluster (CancelAllSignIn) — incl.
// the background blocker holding the fork a.mu — so a NEW browser opens at
// once and the freed a.mu lets the data-plane read the fresh token in seconds
// instead of queueing ~5 min behind the old plugin; (4) spawns a detached
// goroutine to acquire+probe and
// returns UNVERIFIED immediately ("signing in"). The eventual HEALTHY/UNHEALTHY
// verdict reaches the UI via the WatchClusters stream (processValidationResult →
// watchers); the desktop binding reads it from the watch, not this response.
//
// A key that is not a visible kubeconfig context (the kubeconfig lookup always
// wins) gets ClusterScope.ProbeUnknownKey's answer, NotFound without one. An
// extension answers a key of its remote shape with UNKNOWN and an EMPTY
// error_message — without revealing membership; old web clients rely on the
// empty error_message to leave the probing state — or, where it knows it, with
// the health of a remote cluster the viewer sees.
//
// A kubeconfig context the scope hides answers exactly like an absent
// one, before any probe side effect; a scope error ("policy not loaded" →
// Unavailable) is checked first.
func (s *ClusterService) ProbeCluster(ctx context.Context, req *pbv1.ProbeClusterRequest) (*pbv1.ProbeClusterResponse, error) {
	if req.GetClusterName() == "" {
		return nil, status.Errorf(codes.InvalidArgument, "cluster_name is required")
	}
	cluster, exists := s.clusterManager.GetClusterByName(req.ClusterName)
	if exists {
		visible, err := s.directVisible(ctx, req.ClusterName)
		if err != nil {
			return nil, err
		}
		exists = visible
	}
	if !exists {
		if s.scope != nil {
			if response, ok := s.scope.ProbeUnknownKey(ctx, req.ClusterName); ok {
				return response, nil
			}
		}
		return nil, status.Errorf(codes.NotFound, "cluster %q not found", req.ClusterName)
	}

	// Skip-green: a genuinely-green HEALTHY cluster already holds valid creds —
	// nothing to sign in. Return green without spawning a plugin (the frontend
	// short-circuits healthy clusters too; this is the backend belt-and-suspenders).
	//
	// The guard reads the VISIBLE-status projection, not the owner
	// Status. A HEALTHY-overlay cluster (controlplane unreachable → connectivity
	// RED) projects UNHEALTHY via EffectiveStatus, so it does NOT skip-green — it
	// falls through to runProbeAttempt (explicit-click plugin launch is the intended
	// UX, an accepted trade-off). cluster.unreachableOverlay is unexported in
	// package kubernetes; kubernetes.EffectiveStatus(cluster) is the SAME projection
	// the read paths use.
	if kubernetes.EffectiveStatus(cluster) == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
		return &pbv1.ProbeClusterResponse{
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		}, nil
	}

	s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithField(
		"cluster_name", req.ClusterName,
	).Info("ProbeCluster: explicit probe requested")

	// Bump the generation BEFORE killing the predecessor, so the killed attempt
	// observes the newer gen at its post-kill record check and drops its stale
	// UNHEALTHY (supersede guard — see runProbeAttempt).
	gen := s.nextProbeGen(req.ClusterName)
	// Self-kill guard — INVARIANT: CancelAllSignIn MUST run synchronously
	// HERE, strictly BEFORE `go runProbeAttempt` below. It SIGKILLs every in-flight
	// launch for the cluster — including the background blocker holding the
	// fork a.mu — so a.mu frees immediately and the freshly-signed-in token feeds
	// the data-plane in seconds (not at the 300s deadline). The probe's OWN A_probe
	// launch is created only inside runProbeAttempt's goroutine, so it does not yet
	// exist and cannot be self-killed. Do NOT move this after the goroutine spawn.
	s.clusterManager.CancelAllSignIn(req.ClusterName)

	// Acquire+probe OFF the RPC (the plugin is engine-bounded, decoupled from this
	// ctx). Return immediately; the verdict arrives via the cluster watch.
	go s.runProbeAttempt(req.ClusterName, gen)

	return &pbv1.ProbeClusterResponse{
		Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED,
	}, nil
}

// runProbeAttempt is the detached worker for one ProbeCluster click.
// It builds the probe client and runs ServerVersion() — which blocks on the
// exec plugin under the engine-owned ctx — then records the verdict (HEALTHY +
// resume soft-held informers, or UNHEALTHY) via RecordProbeResult, but ONLY while
// `gen` is still the cluster's current generation. A superseded/killed attempt is
// dropped so its stale result never wins last-write. Detached from the RPC ctx:
// uses context.Background(). The client request deadline is sized to the
// interactive sign-in budget PLUS the GET budget — see probeClusterTimeout
// — because restConfig.Timeout bounds getCreds (the minutes-long browser sign-in)
// AND the API GET together; the plugin lifetime itself is the engine's. The
// terminal status reaches the UI via the cluster watch.
func (s *ClusterService) runProbeAttempt(clusterName string, gen uint64) {
	// A slow (>5s) browser sign-in must NOT expire the request
	// deadline before the post-sign-in API GET (that produced a false UNHEALTHY:
	// getCreds succeeded + cached the token, but the GET failed deadline-exceeded).
	// A Silent plugin never opens a browser — size the probe to the SHORT
	// non-interactive budget so an unreachable endpoint fails fast instead of hanging the
	// reconnect banner for ~5m5s. Interactive/Unknown keep the generous interactive budget
	// + the GET headroom.
	probeTimeout := s.clusterManager.ProbeTimeout(clusterName)
	if probeTimeout >= s.clusterManager.InteractiveSignInTimeout() {
		probeTimeout += probeClusterTimeout
	}

	// Build via the eager probe path. ExecIntentProbe = acquireAllowed=true,
	// respectCooldown=false, interactive forceNever-for-Silent (probeExecInteractive). The
	// probe's OWN execResolveSF.Do is created HERE, inside the goroutine — strictly
	// AFTER ProbeCluster's pre-spawn CancelAllSignIn (kill→Forget). The Forget
	// broke the dying SF, so this fresh Do does not join it / inherit the kill-error.
	restConfig, err := s.clusterManager.GetExecRestConfig(context.Background(), clusterName, kubernetes.ExecIntentProbe)
	if err != nil {
		if !s.isProbeGenCurrent(clusterName, gen) {
			return
		}
		// Error is embedded in the message: this console log format does not render
		// WithField/WithError fields, so the cause must be in the message text.
		s.logger.TypedWithContext(context.Background(), logpkg.LogTypeGRPC).Error(
			"ProbeCluster: failed to build client for " + clusterName + ": " + err.Error())
		s.clusterManager.RecordProbeResult(clusterName, err)
		return
	}
	// restConfig.Timeout bounds getCreds (the minutes-long browser sign-in) AND the GET
	// together.
	restConfig.Timeout = probeTimeout

	client, err := clientgo.NewForConfig(restConfig)
	if err != nil {
		if !s.isProbeGenCurrent(clusterName, gen) {
			return
		}
		s.logger.TypedWithContext(context.Background(), logpkg.LogTypeGRPC).Error(
			"ProbeCluster: failed to build client for " + clusterName + ": " + err.Error())
		s.clusterManager.RecordProbeResult(clusterName, err)
		return
	}

	_, vErr := client.Discovery().ServerVersion()
	// Supersede check AFTER the (possibly minutes-long) acquire: if a newer click
	// bumped the generation (and killed this plugin), drop the result so a killed
	// attempt's UNHEALTHY never overwrites the winner.
	if !s.isProbeGenCurrent(clusterName, gen) {
		return
	}
	if vErr != nil {
		// Error in the message text (this log format drops WithField/WithError).
		s.logger.TypedWithContext(context.Background(), logpkg.LogTypeGRPC).Warn(
			"ProbeCluster: probe failed for " + clusterName + ": " + vErr.Error())
		s.clusterManager.RecordProbeResult(clusterName, vErr)
		return
	}

	// Clear NeedsAuth on the owner FIRST — un-pauses ALL background
	// vectors (the skip-tick vectors resume on their next tick once
	// IsBackgroundPaused flips to false). Resets the fire-once arm. The explicit
	// kick + revive below remain as the fast-resume nudges for the two
	// vectors that do not self-resume on the next tick. nil-safe receiver.
	s.clusterManager.OnSuccess(clusterName)

	// Success — clear the behavioral-gate cooldown so the background path may
	// silently re-mint again: a successful sign-in is the ONLY signal the session is
	// live again. Safe to clear before/after the resume — suspended informers rebuild
	// lazily on the next re-subscribe, strictly after this branch, so they see the
	// cleared cooldown regardless of order.
	s.clusterManager.ClearAuthCooldown(clusterName)

	// Nudge the metrics poller to fast-poll now that sign-in succeeded,
	// so metrics recover in seconds instead of waiting up to SlowInterval (120s).
	// nil-safe; harmless no-op when no poller entry is live or in server/standalone.
	// Strictly a success-branch action — failure paths above already
	// returned, so the kick never fires on a failed/superseded probe.
	if s.kicker != nil {
		s.kicker.Kick(clusterName)
	}

	// Clear any soft-hold so the cluster greens and re-acquires. The backend
	// does NOT proactively rebuild live watches here; they re-establish when the
	// frontend re-subscribes after the cluster greens. Logged but non-fatal to the
	// HEALTHY verdict (the probe itself succeeded).
	if rErr := s.clusterManager.ResumeSuspendedInformers(clusterName); rErr != nil {
		s.logger.TypedWithContext(context.Background(), logpkg.LogTypeGRPC).WithField(
			"cluster_name", clusterName,
		).WithError(rErr).Warn("ProbeCluster: resume of suspended informers failed (status still set HEALTHY)")
	}
	s.clusterManager.RecordProbeResult(clusterName, nil)
}

// nextProbeGen bumps and returns the per-cluster sign-in generation for a fresh
// ProbeCluster click (supersede guard). Monotonic per cluster,
// independent across clusters.
func (s *ClusterService) nextProbeGen(clusterName string) uint64 {
	s.probeGenMu.Lock()
	defer s.probeGenMu.Unlock()
	s.probeGen[clusterName]++
	return s.probeGen[clusterName]
}

// isProbeGenCurrent reports whether gen is still the latest generation for the
// cluster — i.e. this probe attempt has not been superseded by a newer click.
func (s *ClusterService) isProbeGenCurrent(clusterName string, gen uint64) bool {
	s.probeGenMu.Lock()
	defer s.probeGenMu.Unlock()
	return s.probeGen[clusterName] == gen
}

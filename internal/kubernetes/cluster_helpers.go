// Package kubernetes - cluster_helpers.go
//
// Utility helpers for ClusterManager:
//   - RetryBackoff + DefaultRetryBackoff + Get + MaxAttempts: simple
//     backoff schedule for file-watcher retries
//   - cloneCluster / cloneClusters: deep-ish copy of Cluster state for
//     before/after diffing across kubeconfig reloads
//   - preserveHealthData: copies health-related fields from old to new
//     Cluster so RefreshConfig keeps validation state across reloads
//   - DirectClusterProto / DirectClusterInfo / ClusterInfoFromProto: the ONE
//     public projection of a direct (kubeconfig) cluster, shared by the
//     WatchClusters events (mapClusterToProto), ListClusters/GetCluster and an
//     extension's cluster list. provider=DIRECT is set here and nowhere else.
package kubernetes

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// RetryBackoff holds the backoff configuration for retry logic.
type RetryBackoff struct {
	Attempts []time.Duration // Delays for each attempt
}

// DefaultRetryBackoff returns the default backoff configuration.
//
// Default: [100ms, 500ms, 1s] (3 attempts, exponential backoff)
//
// Used by the file watcher on kubeconfig read errors.
func DefaultRetryBackoff() *RetryBackoff {
	return &RetryBackoff{
		Attempts: []time.Duration{
			100 * time.Millisecond,
			500 * time.Millisecond,
			1 * time.Second,
		},
	}
}

// Get returns the delay for an attempt (0-indexed).
//
// If attempt >= len(Attempts), it returns the last delay.
func (rb *RetryBackoff) Get(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(rb.Attempts) {
		attempt = len(rb.Attempts) - 1
	}
	return rb.Attempts[attempt]
}

// MaxAttempts returns the number of attempts.
func (rb *RetryBackoff) MaxAttempts() int {
	return len(rb.Attempts)
}

// Clone creates a deep copy of Cluster (all fields are scalar/value types).
//
// Used by callers of the read-side API (for example, ListClusters) so they do not
// share pointers to mutable Cluster structs, which race with
// concurrent writes from processValidationResult / RefreshConfig under
// clustersMutex.Lock(). Without a deep copy, reads after the RLock is released form a
// data race detectable with `go test -race`.
//
// Safe for a nil receiver: returns nil.
func (c *Cluster) Clone() *Cluster {
	if c == nil {
		return nil
	}
	return &Cluster{
		ID:                 c.ID,
		Name:               c.Name,
		Server:             c.Server,
		Status:             c.Status,
		Context:            c.Context,
		Username:           c.Username,
		AuthFingerprint:    c.AuthFingerprint,
		Namespace:          c.Namespace,
		Version:            c.Version,
		VersionLastUpdate:  c.VersionLastUpdate,
		LastCheck:          c.LastCheck,
		ErrorMessage:       c.ErrorMessage,
		Reason:             c.Reason,
		hasProxy:           c.hasProxy,           // preserve the cached proxy flag through Clone
		unreachableOverlay: c.unreachableOverlay, // preserve the connectivity overlay through Clone (guards against Clone dropping it)
		checks:             c.checks,
	}
}

// cloneCluster copies a cluster (legacy package-private alias for Clone).
//
// Used to keep the old state during a diff. Kept for backward
// compatibility with existing call sites (cluster_diff.go, cluster_helpers.go).
func cloneCluster(c *Cluster) *Cluster {
	return c.Clone()
}

// cloneClusters copies a map of clusters.
//
// Used by the file watcher to keep the old state before a reload.
func cloneClusters(clusters map[string]*Cluster) map[string]*Cluster {
	cloned := make(map[string]*Cluster, len(clusters))
	for k, v := range clusters {
		cloned[k] = cloneCluster(v)
	}
	return cloned
}

// preserveHealthData copies health-related fields from old cluster to new cluster.
//
// Called during RefreshConfig to preserve validation state across kubeconfig reloads.
// Preserves:
//   - Status: current health status (HEALTHY/UNHEALTHY/UNKNOWN)
//   - Version: cached Kubernetes version
//   - VersionLastUpdate: timestamp for version cache TTL
//   - LastCheck: timestamp of last health check
//   - ErrorMessage: error from last failed health check
//   - Reason: machine-readable status reason — kept coherent with
//     the preserved Status (else a reload would surface UNHEALTHY with no reason)
//   - checks: how the passes check it, for /debug/clusters
func preserveHealthData(newCluster, oldCluster *Cluster) {
	if newCluster == nil || oldCluster == nil {
		return
	}
	newCluster.Status = oldCluster.Status
	newCluster.Version = oldCluster.Version
	newCluster.VersionLastUpdate = oldCluster.VersionLastUpdate
	newCluster.LastCheck = oldCluster.LastCheck
	newCluster.ErrorMessage = oldCluster.ErrorMessage
	newCluster.Reason = oldCluster.Reason
	newCluster.checks = oldCluster.checks
}

// effectiveStatus returns the VISIBLE cluster status, applying the connectivity
// overlay. An overlay-eligible cluster — UNVERIFIED OR HEALTHY interactive,
// the set defined by isOverlayEligible — whose controlplane is unreachable
// (unreachableOverlay set by the reachability worker) is projected to UNHEALTHY
// (flat RED-connectivity) — cluster.Status itself stays at the owner-truth
// (UNVERIFIED or HEALTHY). Every other status passes through verbatim; the overlay
// re-projects UNVERIFIED OR HEALTHY only. Caller MUST hold (at least)
// clustersMutex.RLock — it reads unreachableOverlay.
func effectiveStatus(cluster *Cluster) pbv1.ClusterStatus {
	if isOverlayEligible(cluster.Status) && cluster.unreachableOverlay {
		return pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
	}
	return cluster.Status
}

// EffectiveStatus is the EXPORTED visible-status projection for callers OUTSIDE
// package kubernetes (the gRPC service read paths: ListClusters / GetCluster /
// WatchClusters initial snapshot). It is a thin wrapper over the
// internal effectiveStatus so there is ONE projection rule, not two. The caller
// passes a *Cluster obtained from ClusterManager.ListClusters()/GetClusterByName()
// — both return Clone()d copies (cluster.go) that carry the overlay bit
// so this is race-safe (the caller owns a private copy, no lock needed).
// Nil-safe: returns the ClusterStatus zero value (CLUSTER_STATUS_UNKNOWN) for a
// nil cluster. NOTE: the ClusterStatus enum has NO _UNSPECIFIED member — its zero
// value is _UNKNOWN (=0); _UNSPECIFIED exists only on the SEPARATE
// ClusterStatusReason enum (see gen/go/scout/v1/common.pb.go).
func EffectiveStatus(cluster *Cluster) pbv1.ClusterStatus {
	if cluster == nil {
		return pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN
	}
	return effectiveStatus(cluster)
}

// mapClusterToProto maps the internal Cluster to the proto Cluster.
//
// Used when sending ClusterUpdate events in WatchClusters. Thin alias of
// DirectClusterProto so the event path cannot drift from List/Get.
func mapClusterToProto(cluster *Cluster) *pbv1.Cluster {
	return DirectClusterProto(cluster)
}

// DirectClusterProto is THE public projection of a direct (kubeconfig) cluster.
// Every message that carries a direct cluster — WatchClusters events,
// the WatchClusters snapshot, ListClusters and GetCluster (via DirectClusterInfo)
// and an extension's cluster list — is built here, so provider=DIRECT and the
// field set cannot differ between paths.
//
// Id is the routing key: the kubeconfig context name, unchanged since the field
// appeared. Phase stays UNSPECIFIED: it describes a remote cluster's
// registration only.
//
// The status goes through effectiveStatus (the connectivity overlay). The
// caller passes a private copy (Clone / snapshot) or holds clustersMutex, exactly
// as for the former mapClusterToProto. Nil-safe: returns nil.
func DirectClusterProto(cluster *Cluster) *pbv1.Cluster {
	if cluster == nil {
		return nil
	}

	var lastCheckProto *timestamppb.Timestamp
	if !cluster.LastCheck.IsZero() {
		lastCheckProto = timestamppb.New(cluster.LastCheck)
	}

	return &pbv1.Cluster{
		Id:           cluster.Context,
		Name:         cluster.Name,
		Server:       cluster.Server,
		Status:       effectiveStatus(cluster), // overlay re-projection chokepoint
		Context:      cluster.Context,
		Namespace:    cluster.Namespace,
		Version:      cluster.Version,
		Username:     cluster.Username,
		LastCheck:    lastCheckProto,
		ErrorMessage: cluster.ErrorMessage,
		Reason:       cluster.Reason, // stays UNSPECIFIED for the overlay case — connectivity, not auth
		Provider:     pbv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT,
	}
}

// DirectClusterInfo is the ListClusters/GetCluster form of DirectClusterProto.
// isActive is the only field ClusterInfo has beyond Cluster; the caller decides
// it (context == current context). Nil-safe: returns nil.
func DirectClusterInfo(cluster *Cluster, isActive bool) *pbv1.ClusterInfo {
	return ClusterInfoFromProto(DirectClusterProto(cluster), isActive)
}

// ClusterInfoFromProto converts a published Cluster message into the ClusterInfo
// shape field by field (a whitelist: nothing reaches ClusterInfo that the Cluster
// projection did not already publish). Shared by the direct path and an
// extension's cluster list, so List/Get and Watch carry the same values for
// the same record. The two
// messages are near-duplicates; ClusterInfo adds only is_active.
//
// LastCheck is copied, not aliased, so the result is independent of p.
// Nil-safe: returns nil.
func ClusterInfoFromProto(p *pbv1.Cluster, isActive bool) *pbv1.ClusterInfo {
	if p == nil {
		return nil
	}
	var lastCheck *timestamppb.Timestamp
	if p.GetLastCheck() != nil {
		lastCheck = &timestamppb.Timestamp{Seconds: p.GetLastCheck().GetSeconds(), Nanos: p.GetLastCheck().GetNanos()}
	}
	return &pbv1.ClusterInfo{
		Id:             p.GetId(),
		Name:           p.GetName(),
		Server:         p.GetServer(),
		Context:        p.GetContext(),
		Namespace:      p.GetNamespace(),
		IsActive:       isActive,
		Status:         p.GetStatus(),
		Version:        p.GetVersion(),
		Username:       p.GetUsername(),
		LastCheck:      lastCheck,
		ErrorMessage:   p.GetErrorMessage(),
		Reason:         p.GetReason(),
		Provider:       p.GetProvider(),
		Phase:          p.GetPhase(),
		TunnelReplicas: tunnelReplicasCopy(p.GetTunnelReplicas()),
	}
}

// tunnelReplicasCopy copies a remote cluster's partial replica counts so the
// ClusterInfo is independent of p, like LastCheck. Nil stays nil.
func tunnelReplicasCopy(replicas *pbv1.TunnelReplicas) *pbv1.TunnelReplicas {
	if replicas == nil {
		return nil
	}
	return &pbv1.TunnelReplicas{Expected: replicas.GetExpected(), Connected: replicas.GetConnected()}
}

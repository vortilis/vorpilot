// cluster_ready.go — backend defense-in-depth: a shared readiness
// gate refusing resource access (subscribe / get / list / node-stats / events /
// logs) for a cluster that is not ready (UNVERIFIED = exec-auth needs
// click-to-connect sign-in; UNHEALTHY = failed). Applied at every resource-data
// RPC entry so the premature-🔴 + dead-stream pathology (an eager subscription
// on a not-yet-signed-in cluster) is impossible regardless of client behaviour,
// and every other resource RPC returns one explicit, retryable FailedPrecondition
// instead of a varied generic failure. The metrics aggregators/enrichers are
// subscription-driven and gated transitively (NOT at InformerPool.GetOrCreate,
// which has no self-recovery for enrichers). A cluster hidden from the caller by
// the visibility gate passes this gate as if it were absent.
package service

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// clusterAccessBlockedStatus reports whether resource access to a cluster in this
// status must be REFUSED: UNVERIFIED (exec-auth needs
// click-to-connect) or UNHEALTHY (failed). HEALTHY and the transient UNKNOWN are
// allowed (a normal cluster's brief startup state — exec-auth defer clusters are
// UNVERIFIED, never UNKNOWN, so this still covers 100% of the sign-in pathology).
//
// NOTE (lenient by choice): to switch to the STRICT "only
// HEALTHY" invariant, change the body to
// `status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY` — but then ensure
// integration harnesses wait for HEALTHY before resource access, or the UNKNOWN
// startup window will reject and flake the watch/subscription suites.
func clusterAccessBlockedStatus(status pbv1.ClusterStatus) bool {
	return status == pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED ||
		status == pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
}

// requireClusterReady returns a gRPC FailedPrecondition error when clusterID's
// cluster is not ready for resource access, else nil. The caller returns it in its
// own handler signature form (unary `return nil, err`; streaming `return err`).
//
// Nil-safe: cm == nil (embedded / tests with no ClusterManager) → nil (allow).
// Absent cluster (GetClusterByName !ok) → nil (left to existing not-found
// handling). GetClusterByName returns a Clone, so reading cl.Status here is
// race-free against processValidationResult's status writes.
//
// A cluster the visibility gate refuses for the caller in ctx —
// hidden, or policy not loaded yet — is treated like an absent one (nil).
// Its status text would otherwise reveal that the cluster exists; the gated
// call the handler makes next (execRestConfig, InformerPool.GetOrCreate,
// the WatchResources entry check) answers with the missing-context error or
// Unavailable.
func requireClusterReady(ctx context.Context, cm *kubernetes.ClusterManager, clusterID string) error {
	if cm == nil {
		return nil
	}
	if cm.CheckAccess(ctx, clusterID) != nil {
		return nil
	}
	cl, ok := cm.GetClusterByName(clusterID)
	if !ok || !clusterAccessBlockedStatus(cl.Status) {
		return nil
	}
	return clusterNotReadyError(clusterID, cl.Status)
}

// clusterNotReadyError is the FailedPrecondition answer for a cluster whose
// status blocks resource access (clusterAccessBlockedStatus).
func clusterNotReadyError(clusterID string, clusterStatus pbv1.ClusterStatus) error {
	return status.Errorf(codes.FailedPrecondition,
		"cluster %q is not ready for resource access (status: %s); sign in / wait for HEALTHY, then retry",
		clusterID, clusterStatus.String())
}

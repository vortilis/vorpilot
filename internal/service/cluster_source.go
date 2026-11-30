// cluster_source.go is the seam through which an extension serves
// ClusterService from a cluster list of its own. Without hooks —
// Desktop, Server CE, the free core — every RPC reads ClusterManager through
// the direct projection (cluster.go).
//
// Two hooks, set by the extension before the server serves:
//   - ClusterSource answers ListClusters / GetCluster / WatchClusters for the
//     caller: kubeconfig and remote clusters, already filtered by the caller's
//     visibility. Its errors are gRPC statuses, except ErrClusterNotFound,
//     which this file turns into the same NotFound the direct path answers.
//   - ClusterScope narrows ProbeCluster / ForceRevalidate: whether the caller
//     sees a kubeconfig context, how many of them ForceRevalidate counts, and
//     the answer for a key that is not a kubeconfig context (a key of the
//     extension's remote shape gets a syntactic or health answer instead of
//     NotFound). The probe mechanics —
//     the sign-in generation, CancelAllSignIn, the detached attempt — stay in
//     cluster.go.
package service

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// ErrClusterNotFound is what ClusterSource.Get returns for a key the caller
// does not see (absent or hidden alike); GetCluster answers it with the
// direct path's NotFound text.
var ErrClusterNotFound = errors.New("cluster not found")

// ClusterSource is an extension's caller-scoped cluster list.
// Every call waits for the source's readiness as its viewer requires; errors
// other than ErrClusterNotFound are returned to the client as they are.
type ClusterSource interface {
	List(ctx context.Context) (*pbv1.ListClustersResponse, error)
	Get(ctx context.Context, key string) (*pbv1.ClusterInfo, error)
	// Subscribe returns the caller's snapshot and a subscription for every
	// change after it.
	Subscribe(ctx context.Context) (ClusterSubscription, []*pbv1.Cluster, error)
}

// ClusterSubscription delivers the changes after a ClusterSource snapshot.
// Next blocks for the next update; a tick on heartbeat yields a HEARTBEAT
// update. It returns an error when the subscription ends (a gRPC status).
// Close is idempotent.
type ClusterSubscription interface {
	Next(ctx context.Context, heartbeat <-chan time.Time) (*pbv1.ClusterUpdate, error)
	Close()
}

// ClusterScope narrows ProbeCluster and ForceRevalidate to the caller.
//   - DirectVisible: whether the caller sees an existing kubeconfig context;
//     an error (already a gRPC status, e.g. policy not loaded → Unavailable)
//     stops the RPC before any side effect.
//   - DirectCount: maps ClusterManager's cluster count of ForceRevalidate("")
//     to the caller's view; an error stops the RPC before anything is
//     triggered.
//   - ProbeUnknownKey: the answer of ProbeCluster for a key that is not a
//     visible kubeconfig context; ok=false answers NotFound.
//   - RevalidateUnknownKey: the same for ForceRevalidate of one key; ok=false
//     answers NotFound, otherwise triggered is validation_triggered.
//   - RevalidateAll: schedules what ForceRevalidate("") does beyond the
//     kubeconfig pass (remote clusters' health); never part of clusters_count.
type ClusterScope interface {
	DirectVisible(ctx context.Context, key string) (bool, error)
	DirectCount(ctx context.Context) (func(int) int, error)
	ProbeUnknownKey(ctx context.Context, key string) (response *pbv1.ProbeClusterResponse, ok bool)
	RevalidateUnknownKey(ctx context.Context, key string) (triggered, ok bool)
	RevalidateAll(ctx context.Context)
}

// SetClusterSource serves ListClusters / GetCluster / WatchClusters from
// source; nil keeps the ClusterManager path. NOT synchronised: call before the
// server serves.
func (s *ClusterService) SetClusterSource(source ClusterSource) {
	s.source = source
}

// SetClusterScope narrows ProbeCluster / ForceRevalidate to the caller; nil
// keeps every kubeconfig context visible and every other key NotFound. NOT
// synchronised: call before the server serves.
func (s *ClusterService) SetClusterScope(scope ClusterScope) {
	s.scope = scope
}

// directVisible decides an existing kubeconfig context for the caller.
func (s *ClusterService) directVisible(ctx context.Context, key string) (bool, error) {
	if s.scope == nil {
		return true, nil
	}
	return s.scope.DirectVisible(ctx, key)
}

// directCountScope maps ForceRevalidate's kubeconfig count to the caller.
func (s *ClusterService) directCountScope(ctx context.Context) (func(int) int, error) {
	if s.scope == nil {
		return func(count int) int { return count }, nil
	}
	return s.scope.DirectCount(ctx)
}

func (s *ClusterService) listFromSource(ctx context.Context) (*pbv1.ListClustersResponse, error) {
	return s.source.List(ctx)
}

func (s *ClusterService) getFromSource(ctx context.Context, name string) (*pbv1.GetClusterResponse, error) {
	info, err := s.source.Get(ctx, name)
	if errors.Is(err, ErrClusterNotFound) {
		return nil, status.Errorf(codes.NotFound, "cluster %q not found", name)
	}
	if err != nil {
		return nil, err
	}
	return &pbv1.GetClusterResponse{Cluster: info}, nil
}

// watchFromSource serves WatchClusters from a source subscription: the
// caller's snapshot as ADDED, then every update, a heartbeat per interval. The
// stream ends with the subscription (overflow, the source stopping on this
// replica: the source's status) or with the client.
func (s *ClusterService) watchFromSource(stream pbv1.ClusterService_WatchClustersServer) error {
	ctx := stream.Context()
	subscription, snapshot, err := s.source.Subscribe(ctx)
	if err != nil {
		return err
	}
	defer subscription.Close()

	for _, record := range snapshot {
		if err := stream.Send(&pbv1.ClusterUpdate{Action: pbv1.ClusterUpdate_ADDED, Cluster: record}); err != nil {
			s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithError(err).Error("Failed to send initial cluster snapshot")
			return err
		}
	}
	s.logger.TypedWithContext(ctx, logpkg.LogTypeKubernetes).WithField("cluster_count", len(snapshot)).
		Info("Sent initial cluster list snapshot")

	heartbeat := time.NewTicker(s.heartbeatInterval)
	defer heartbeat.Stop()
	for {
		update, err := subscription.Next(ctx, heartbeat.C)
		if err != nil {
			return s.endSourceWatch(ctx, err)
		}
		if err := stream.Send(update); err != nil {
			s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithError(err).Warn("Failed to send cluster update")
			return err
		}
	}
}

// endSourceWatch maps the end of a subscription to the stream result: a
// client that went away keeps its ctx error, anything else is the source's.
func (s *ClusterService) endSourceWatch(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).Info("WatchClusters stream closed by client")
		return ctx.Err()
	}
	s.logger.TypedWithContext(ctx, logpkg.LogTypeGRPC).WithError(err).Info("WatchClusters cluster list subscription ended")
	return err
}

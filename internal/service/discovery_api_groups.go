// discovery_api_groups.go — DiscoveryService.GetApiGroups: a cluster's API
// groups in one unary answer, for a page that shows what a cluster serves
// (installed add-ons, metrics) without opening the discovery stream.
//
// The groups come from the cluster's discovery cache, which the health
// validator keeps fresh for clusters it fully checks; a cache that is empty
// or stale (an exec-auth cluster only checked for reachability) is filled here
// through the same Background build — an interactive exec plugin is refused,
// an unknown one gets at most one attempt, bounded by its cooldown. A cluster
// that is not ready is refused before anything is built, as resource reads
// are, and only kubeconfig contexts are served: an extension's remote cluster
// has no cache here, and creating one for its key would leave an empty cache
// behind.
package service

import (
	"context"
	"errors"
	"sort"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/k8sstatus"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// apiGroupsSource is what GetApiGroups needs beyond DiscoveryCacheProvider.
// Kept apart so the provider interface (implemented by an extension's test
// harnesses too) does not grow; *kubernetes.ClusterManager implements both.
type apiGroupsSource interface {
	CheckAccess(ctx context.Context, clusterID string) error
	GetClusterByName(name string) (*kubernetes.Cluster, bool)
	EnsureDiscoveryCache(ctx context.Context, clusterID string) (*kubernetes.DiscoveryCache, error)
}

// The ClusterManager must keep serving GetApiGroups: a drifted signature would
// turn the RPC into Unimplemented at run time instead of failing the build.
var _ apiGroupsSource = (*kubernetes.ClusterManager)(nil)

// GetApiGroups returns the cluster's API groups, sorted by name (core first).
func (s *DiscoveryService) GetApiGroups(
	ctx context.Context,
	req *pbv1.GetApiGroupsRequest,
) (*pbv1.GetApiGroupsResponse, error) {
	if req.ClusterId == "" {
		return nil, status.Error(codes.InvalidArgument, "cluster_id is required")
	}
	source, ok := s.clusterManager.(apiGroupsSource)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "API groups are not available")
	}
	if err := apiGroupsGate(ctx, source, req.ClusterId); err != nil {
		return nil, err
	}

	cache, err := source.EnsureDiscoveryCache(ctx, req.ClusterId)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{
			"cluster_id": req.ClusterId,
			"error":      err.Error(),
		}).Warn("GetApiGroups: discovery failed")
		return nil, k8sstatus.Errorf(err, req.ClusterId, "discovery for cluster %q failed: %v", req.ClusterId, err)
	}

	response := &pbv1.GetApiGroupsResponse{Groups: foldAPIGroups(cache.GetSnapshot())}
	if updated := cache.LastUpdated(); !updated.IsZero() {
		response.UpdatedAt = timestamppb.New(updated)
	}
	return response, nil
}

// apiGroupsGate refuses a cluster the caller may not see (NotFound, as an
// absent one; Unavailable while the visibility policy is not loaded), a key
// that is not a kubeconfig context (NotFound) and a cluster that is not ready
// (FailedPrecondition — the same rule and answer as requireClusterReady).
func apiGroupsGate(ctx context.Context, source apiGroupsSource, clusterID string) error {
	if err := source.CheckAccess(ctx, clusterID); err != nil {
		if errors.Is(err, clusteraccess.ErrVisibilityNotLoaded) {
			return k8sstatus.Errorf(err, clusterID, "cluster %q: %v", clusterID, err)
		}
		return status.Error(codes.NotFound, "cluster not found")
	}
	cluster, ok := source.GetClusterByName(clusterID)
	if !ok {
		return status.Error(codes.NotFound, "cluster not found")
	}
	if clusterAccessBlockedStatus(cluster.Status) {
		return clusterNotReadyError(clusterID, cluster.Status)
	}
	return nil
}

// foldAPIGroups folds a discovery snapshot into one entry per group: the
// version of its first resource (ServerPreferredResources may list a group's
// resources under different versions; the first stands for the group) and
// the number of resource types, subresources left out.
func foldAPIGroups(resources []kubernetes.APIResourceInfo) []*pbv1.ApiGroup {
	byName := make(map[string]*pbv1.ApiGroup)
	for _, resource := range resources {
		if strings.Contains(resource.Name, "/") {
			continue
		}
		group, ok := byName[resource.Group]
		if !ok {
			group = &pbv1.ApiGroup{Name: resource.Group, Version: resource.Version}
			byName[resource.Group] = group
		}
		group.ResourceCount++
	}
	groups := make([]*pbv1.ApiGroup, 0, len(byName))
	for _, group := range byName {
		groups = append(groups, group)
	}
	// The core group's name is "", so it sorts first.
	sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	return groups
}

// Package kubernetes - Debug methods for ClusterManager
//
// Contains:
// - GetClustersDebugInfo() - cluster status, health check results
// - GetDiscoveryCacheDebugInfo() - DiscoveryCache stats per cluster
//
// Created: 2025-12-09
package kubernetes

import (
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// ClusterDebugInfo holds debug information about a cluster.
type ClusterDebugInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Server     string `json:"server"`
	Status     string `json:"status"`
	StatusCode int    `json:"status_code"`
	// LastCheck is the last time a check stored its result: every full and
	// exec_gate pass, a reach pass only when it changes the status, an
	// unverified_reach or healthy_reach pass never.
	LastCheck    time.Time `json:"last_check"`
	LastCheckAgo string    `json:"last_check_ago"`
	// LastPass is how the last background pass checked the cluster: full,
	// exec_gate, reach, unverified_reach or healthy_reach; "" before the first.
	LastPass    string    `json:"last_pass,omitempty"`
	LastPassAt  time.Time `json:"last_pass_at,omitzero"`
	LastPassAgo string    `json:"last_pass_ago,omitempty"`
	// LastReachCheck is the last pass settled by a dial of the API server alone;
	// unset when there was none (a full validation each time, a proxied host).
	LastReachCheck     time.Time `json:"last_reach_check,omitzero"`
	LastReachCheckAgo  string    `json:"last_reach_check_ago,omitempty"`
	ErrorMessage       string    `json:"error_message,omitempty"`
	KubernetesVersion  string    `json:"kubernetes_version,omitempty"`
	VersionLastUpdate  time.Time `json:"version_last_update,omitempty"`
	DiscoveryResources int       `json:"discovery_resources"` // Count of resources in DiscoveryCache
}

// ClustersDebugInfo holds the full debug information about the clusters.
type ClustersDebugInfo struct {
	TotalClusters            int                `json:"total_clusters"`
	HealthyClusters          int                `json:"healthy_clusters"`
	UnhealthyClusters        int                `json:"unhealthy_clusters"`
	ValidationInterval       string             `json:"validation_interval"`
	ValidationTimeout        string             `json:"validation_timeout"`
	ValidationWorkers        int                `json:"validation_workers"`
	InitialValidationWorkers int                `json:"initial_validation_workers"`
	LastValidation           time.Time          `json:"last_validation"`
	LastValidationAgo        string             `json:"last_validation_ago"`
	Clusters                 []ClusterDebugInfo `json:"clusters"`
}

// DiscoveryCacheDebugInfo holds debug information about the DiscoveryCache of one cluster.
type DiscoveryCacheDebugInfo struct {
	ClusterID      string    `json:"cluster_id"`
	ResourceCount  int       `json:"resource_count"`
	IsEmpty        bool      `json:"is_empty"`
	LastUpdated    time.Time `json:"last_updated"`
	LastUpdatedAgo string    `json:"last_updated_ago"`
}

// DiscoveryCachesDebugInfo holds the full debug information about all DiscoveryCaches.
type DiscoveryCachesDebugInfo struct {
	TotalCaches int                       `json:"total_caches"`
	Caches      []DiscoveryCacheDebugInfo `json:"caches"`
}

// clusterStatusToString converts a protobuf ClusterStatus to a string.
func clusterStatusToString(status pbv1.ClusterStatus) string {
	switch status {
	case pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY:
		return "HEALTHY"
	case pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY:
		return "UNHEALTHY"
	case pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN:
		return "UNKNOWN"
	case pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED:
		return "UNVERIFIED"
	default:
		return "UNSPECIFIED"
	}
}

// formatDuration formats a duration in a readable form.
func formatDuration(d time.Duration) string {
	if d < time.Second {
		return "just now"
	}
	if d < time.Minute {
		return d.Round(time.Second).String()
	}
	if d < time.Hour {
		return d.Round(time.Second).String()
	}
	return d.Round(time.Minute).String()
}

// agoOrNone is formatDuration since at; "" for a time that never was.
func agoOrNone(now, at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return formatDuration(now.Sub(at))
}

// GetClustersDebugInfo returns debug information about all clusters.
// It includes the status, health check results and kubernetes version.
//
// Thread-safe: uses an RLock for reading.
func (cm *ClusterManager) GetClustersDebugInfo() *ClustersDebugInfo {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()

	now := time.Now()

	info := &ClustersDebugInfo{
		TotalClusters:            len(cm.clusters),
		ValidationInterval:       cm.managerConfig.ValidationInterval.String(),
		ValidationTimeout:        cm.managerConfig.ValidationTimeout.String(),
		ValidationWorkers:        cm.managerConfig.ValidationWorkers,
		InitialValidationWorkers: cm.managerConfig.InitialValidationWorkers,
		LastValidation:           cm.lastValidation,
		LastValidationAgo:        formatDuration(now.Sub(cm.lastValidation)),
		Clusters:                 make([]ClusterDebugInfo, 0, len(cm.clusters)),
	}

	for _, cluster := range cm.clusters {
		// Get discovery cache resource count
		discoveryResources := 0
		cm.discoveryCacheMutex.RLock()
		if cache, exists := cm.discoveryCache[cluster.ID]; exists {
			discoveryResources = cache.ResourceCount()
		}
		cm.discoveryCacheMutex.RUnlock()

		clusterInfo := ClusterDebugInfo{
			ID:                 cluster.ID,
			Name:               cluster.Name,
			Server:             cluster.Server,
			Status:             clusterStatusToString(cluster.Status),
			StatusCode:         int(cluster.Status),
			LastCheck:          cluster.LastCheck,
			LastCheckAgo:       formatDuration(now.Sub(cluster.LastCheck)),
			LastPass:           cluster.checks.bucket,
			LastPassAt:         cluster.checks.at,
			LastPassAgo:        agoOrNone(now, cluster.checks.at),
			LastReachCheck:     cluster.checks.dialed,
			LastReachCheckAgo:  agoOrNone(now, cluster.checks.dialed),
			ErrorMessage:       cluster.ErrorMessage,
			KubernetesVersion:  cluster.Version,
			VersionLastUpdate:  cluster.VersionLastUpdate,
			DiscoveryResources: discoveryResources,
		}

		switch cluster.Status {
		case pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY:
			info.HealthyClusters++
		case pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY:
			info.UnhealthyClusters++
		}

		info.Clusters = append(info.Clusters, clusterInfo)
	}

	return info
}

// GetDiscoveryCacheDebugInfo returns debug information about all DiscoveryCaches.
//
// Thread-safe: uses an RLock for reading.
func (cm *ClusterManager) GetDiscoveryCacheDebugInfo() *DiscoveryCachesDebugInfo {
	cm.discoveryCacheMutex.RLock()
	defer cm.discoveryCacheMutex.RUnlock()

	now := time.Now()

	info := &DiscoveryCachesDebugInfo{
		TotalCaches: len(cm.discoveryCache),
		Caches:      make([]DiscoveryCacheDebugInfo, 0, len(cm.discoveryCache)),
	}

	for clusterID, cache := range cm.discoveryCache {
		lastUpdated := cache.LastUpdated()
		cacheInfo := DiscoveryCacheDebugInfo{
			ClusterID:      clusterID,
			ResourceCount:  cache.ResourceCount(),
			IsEmpty:        cache.IsEmpty(),
			LastUpdated:    lastUpdated,
			LastUpdatedAgo: formatDuration(now.Sub(lastUpdated)),
		}
		info.Caches = append(info.Caches, cacheInfo)
	}

	return info
}

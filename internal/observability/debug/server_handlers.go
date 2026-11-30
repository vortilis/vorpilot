// Package debug - server_handlers.go
//
// JSON HTTP endpoint handlers for the debug server (non-health, non-pprof).
//   - handleRoot: discovery page listing available endpoints
//   - handleState + collectState + RuntimeMetrics/InformerState/SubscriptionInfo
//     types: comprehensive system state snapshot
//   - handlePollers: MetricsPollerPool debug info
//   - handleClusters: ClusterManager debug info (status, health)
//   - handleDiscovery: DiscoveryCache debug info (GVR data per cluster)
//   - handleKubeletStats: kubelet stats client observability counters
//   - handleMetricsStore: per-cluster metrics-store state
//
// Health endpoint handler and pprof handlers live in sibling files
// (server_health.go, server_pprof.go respectively).
package debug

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// StateResponse is the full system state.
type StateResponse struct {
	Informers     map[string]InformerState `json:"informers"`
	Subscriptions []SubscriptionInfo       `json:"subscriptions"`
	Metrics       RuntimeMetrics           `json:"metrics"`
	Timestamp     time.Time                `json:"timestamp"`
}

// InformerState is the state of an informer.
type InformerState struct {
	Status          string    `json:"status"` // ACTIVE/STALE
	RefCount        int32     `json:"refCount"`
	CacheSize       int       `json:"cacheSize"`
	TTLRemaining    *int64    `json:"ttlRemaining,omitempty"` // seconds until removal
	LastSyncTime    time.Time `json:"lastSyncTime"`
	ResourceVersion string    `json:"resourceVersion"`
	Errors          []string  `json:"errors,omitempty"`
}

// SubscriptionInfo describes a subscription.
type SubscriptionInfo struct {
	ID           string    `json:"id"`
	ClusterName  string    `json:"clusterName"`
	ResourceType string    `json:"resourceType"`
	Namespace    string    `json:"namespace"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"createdAt"`
}

// RuntimeMetrics holds runtime metrics.
type RuntimeMetrics struct {
	Goroutines    int       `json:"goroutines"`
	MemoryUsageMB float64   `json:"memoryUsageMB"`
	GCCount       uint32    `json:"gcCount"`
	LastGCTime    time.Time `json:"lastGCTime"`
	CPUCount      int       `json:"cpuCount"`
}

// handleRoot handles the root endpoint.
func (ds *DebugServer) handleRoot(w http.ResponseWriter, r *http.Request) {
	info := map[string]interface{}{
		"service":   "scout-debug",
		"version":   "1.0.0",
		"timestamp": time.Now().UTC(),
		"endpoints": []string{
			"/debug/state",
			"/debug/pollers",
			"/debug/clusters",
			"/debug/discovery",
			"/debug/kubelet-stats",
			"/debug/metrics-store",
			"/health",
			"/metrics",
			"/debug/pprof/",
		},
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(info); err != nil {
		ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode root response")
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

// handleState handles the debug state endpoint.
func (ds *DebugServer) handleState(w http.ResponseWriter, r *http.Request) {
	state := ds.collectState()

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(state); err != nil {
		ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode state response")
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
}

// handlePollers handles the debug pollers endpoint.
// It returns information about every MetricsPoller in the MetricsPollerPool.
func (ds *DebugServer) handlePollers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if ds.pollerPool == nil {
		// If pollerPool is not initialized, return an empty response
		response := map[string]any{
			"error":     "pollerPool not available",
			"timestamp": time.Now().UTC(),
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode pollers response")
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		}
		return
	}

	// Get debug info from pollerPool
	debugInfo := ds.pollerPool.GetDebugInfo()

	// Add a timestamp
	response := map[string]any{
		"total_pollers":    debugInfo.TotalPollers,
		"cleanup_interval": debugInfo.CleanupInterval.String(),
		"default_ttl":      debugInfo.DefaultTTL.String(),
		"pollers":          debugInfo.Pollers,
		"timestamp":        time.Now().UTC(),
	}

	if err := json.NewEncoder(w).Encode(response); err != nil {
		ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode pollers response")
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
}

// handleClusters handles the debug clusters endpoint.
// It returns information about all clusters, their statuses and health check results.
func (ds *DebugServer) handleClusters(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if ds.clusterManager == nil {
		response := map[string]any{
			"error":     "clusterManager not available",
			"timestamp": time.Now().UTC(),
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode clusters response")
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		}
		return
	}

	debugInfo := ds.clusterManager.GetClustersDebugInfo()

	response := map[string]any{
		"total_clusters":             debugInfo.TotalClusters,
		"healthy_clusters":           debugInfo.HealthyClusters,
		"unhealthy_clusters":         debugInfo.UnhealthyClusters,
		"validation_interval":        debugInfo.ValidationInterval,
		"validation_timeout":         debugInfo.ValidationTimeout,
		"validation_workers":         debugInfo.ValidationWorkers,
		"initial_validation_workers": debugInfo.InitialValidationWorkers,
		"last_validation":            debugInfo.LastValidation,
		"last_validation_ago":        debugInfo.LastValidationAgo,
		"clusters":                   debugInfo.Clusters,
		"timestamp":                  time.Now().UTC(),
	}

	if err := json.NewEncoder(w).Encode(response); err != nil {
		ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode clusters response")
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
}

// handleDiscovery handles the debug discovery endpoint.
// It returns DiscoveryCache information for each cluster (GVR data).
func (ds *DebugServer) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if ds.clusterManager == nil {
		response := map[string]any{
			"error":     "clusterManager not available",
			"timestamp": time.Now().UTC(),
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode discovery response")
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		}
		return
	}

	debugInfo := ds.clusterManager.GetDiscoveryCacheDebugInfo()

	response := map[string]any{
		"total_caches": debugInfo.TotalCaches,
		"caches":       debugInfo.Caches,
		"timestamp":    time.Now().UTC(),
	}

	if err := json.NewEncoder(w).Encode(response); err != nil {
		ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode discovery response")
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
}

// handleKubeletStats returns kubelet stats client observability counters.
// Added 2026-03-05
func (ds *DebugServer) handleKubeletStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if ds.kubeletStatsClient == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "not available"})
		return
	}
	info := ds.kubeletStatsClient.GetDebugInfo()
	_ = json.NewEncoder(w).Encode(map[string]any{
		"total_requests":  info.TotalRequests,
		"total_errors":    info.TotalErrors,
		"last_request_at": info.LastRequestAt,
		"timestamp":       time.Now().UTC(),
	})
}

// handleMetricsStore returns the metrics-store state of every cluster asked
// about: status, reason, store, family, coverage, backoff.
func (ds *DebugServer) handleMetricsStore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if ds.metricsStoreState == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "not available"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"clusters":  ds.metricsStoreState(),
		"timestamp": time.Now().UTC(),
	})
}

// collectState collects the full system state.
func (ds *DebugServer) collectState() *StateResponse {
	state := &StateResponse{
		Informers:     make(map[string]InformerState),
		Subscriptions: make([]SubscriptionInfo, 0),
		Timestamp:     time.Now().UTC(),
	}

	// Collect informer state from the InformerPool
	if ds.poolRef != nil {
		informerInfos := ds.poolRef.ListAllInformers()
		for _, info := range informerInfos {
			// Convert the TTL duration to seconds for JSON
			var ttlRemaining *int64
			if info.TTLRemaining > 0 {
				seconds := int64(info.TTLRemaining.Seconds())
				ttlRemaining = &seconds
			}

			informerState := InformerState{
				Status:          info.Status.String(),
				RefCount:        info.RefCount,
				CacheSize:       int(info.CacheSize),
				TTLRemaining:    ttlRemaining,
				LastSyncTime:    info.CreatedAt, // TODO: add LastSyncTime to InformerInfo
				ResourceVersion: "",             // TODO: add ResourceVersion to InformerInfo
				Errors:          make([]string, 0),
			}

			// Build a composite key for easier display
			key := fmt.Sprintf("%s/%s/%s", info.ClusterName, info.ResourceType, info.Namespace)
			if info.Namespace == "" {
				key = fmt.Sprintf("%s/%s/cluster-scoped", info.ClusterName, info.ResourceType)
			}

			state.Informers[key] = informerState
		}
	}

	// Collect subscription state
	if ds.subManager != nil {
		subscriptions := ds.subManager.GetAllSubscriptions()
		for _, sub := range subscriptions {
			info := SubscriptionInfo{
				ID:           sub.GetSubscriptionID(),
				ClusterName:  sub.GetClusterName(),
				ResourceType: sub.GetResourceType(),
				Namespace:    sub.GetNamespace(),
				Status:       sub.GetStatus().String(),
				CreatedAt:    sub.GetCreatedAt(),
			}
			state.Subscriptions = append(state.Subscriptions, info)
		}
	}

	// Collect runtime metrics
	state.Metrics = ds.collectRuntimeMetrics()

	return state
}

// collectRuntimeMetrics collects Go runtime metrics.
func (ds *DebugServer) collectRuntimeMetrics() RuntimeMetrics {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	return RuntimeMetrics{
		Goroutines:    runtime.NumGoroutine(),
		MemoryUsageMB: float64(m.Alloc) / 1024 / 1024,
		GCCount:       m.NumGC,
		LastGCTime:    time.Unix(0, int64(m.LastGC)),
		CPUCount:      runtime.NumCPU(),
	}
}

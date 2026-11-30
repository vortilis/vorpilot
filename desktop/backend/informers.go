// Package backend provides Wails bindings for Scout functionality.
// This file exposes informer pool statistics for the debug panel.
package backend

import (
	"time"
)

// InformerInfo contains information about a single informer.
// Mirrors embedded.InformerInfo for Wails binding generation.
type InformerInfo struct {
	Key          string        `json:"key"`
	RefCount     int32         `json:"refCount"`
	Status       string        `json:"status"`
	CacheSize    int32         `json:"cacheSize"`
	CreatedAt    time.Time     `json:"createdAt"`
	ResourceType string        `json:"resourceType"`
	Namespace    string        `json:"namespace"`
	ClusterName  string        `json:"clusterName"`
	TTLRemaining time.Duration `json:"ttlRemaining"`
}

// InformerStatsResponse contains pool statistics and individual informer info.
// Mirrors embedded.InformerStats for Wails binding generation.
type InformerStatsResponse struct {
	ActiveInformers int32          `json:"activeInformers"`
	StaleInformers  int32          `json:"staleInformers"`
	TotalCacheSize  int32          `json:"totalCacheSize"`
	TTLDuration     time.Duration  `json:"ttlDuration"`
	Informers       []InformerInfo `json:"informers"`
}

// GetInformerStats returns informer pool statistics from embedded Scout.
// Used by debug panel to show informer status.
func (b *ScoutBackend) GetInformerStats() InformerStatsResponse {
	stats := b.scoutApp.GetInformerStats()

	// Convert embedded types to backend types for Wails
	informers := make([]InformerInfo, len(stats.Informers))
	for i, info := range stats.Informers {
		informers[i] = InformerInfo{
			Key:          info.Key,
			RefCount:     info.RefCount,
			Status:       info.Status,
			CacheSize:    info.CacheSize,
			CreatedAt:    info.CreatedAt,
			ResourceType: info.ResourceType,
			Namespace:    info.Namespace,
			ClusterName:  info.ClusterName,
			TTLRemaining: info.TTLRemaining,
		}
	}

	return InformerStatsResponse{
		ActiveInformers: stats.ActiveInformers,
		StaleInformers:  stats.StaleInformers,
		TotalCacheSize:  stats.TotalCacheSize,
		TTLDuration:     stats.TTLDuration,
		Informers:       informers,
	}
}

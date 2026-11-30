// Package ops holds the hub's operational metrics — what a running Scout
// serves and what it costs: gRPC requests, the load it puts on each cluster's
// Kubernetes API, the clusters and subscriptions it holds, recovered panics.
// Like package perf, the metrics are package-level so any package can count
// without importing observability/metrics, which registers Collectors once per
// process registry.
//
// Labels never carry a user, a namespace or an object. A cluster is named by
// target_cluster: its human-readable name (ClusterName), not "cluster", which
// monitoring keeps for the source cluster of a scrape (an external label a
// Prometheus would not overwrite).
package ops

import (
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

// TargetClusterLabel names the cluster a series is about.
const TargetClusterLabel = "target_cluster"

// ClusterNamer turns a cluster id into its human-readable name.
type ClusterNamer func(clusterID string) string

var namer atomic.Pointer[ClusterNamer]

// SetClusterNamer installs how ids become names — an extension naming its own
// clusters; nil restores the default: the id itself, which for a kubeconfig
// cluster is the name the UI shows (its context).
func SetClusterNamer(n ClusterNamer) {
	if n == nil {
		namer.Store(nil)
		return
	}
	namer.Store(&n)
}

// ClusterName returns the name of clusterID for a label: the installed
// namer's, or the id when it has none for it.
func ClusterName(clusterID string) string {
	if n := namer.Load(); n != nil {
		if name := (*n)(clusterID); name != "" {
			return name
		}
	}
	return clusterID
}

// Collectors returns the metrics the process registry registers.
func Collectors() []prometheus.Collector {
	return []prometheus.Collector{
		grpcRequests, grpcRequestDuration, grpcStreamsOpen, grpcStreamDuration,
		kubeAPIRequests, kubeAPIRequestDuration,
		panicsRecovered,
		clusterSize,
	}
}

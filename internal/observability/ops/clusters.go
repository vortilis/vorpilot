// clusters.go reports, when scraped, the clusters a process knows and what it
// holds for each: scout_clusters{kind,status}, scout_subscriptions_active and
// scout_informer_cache_bytes_by_cluster by target_cluster. Read from their
// owners at scrape time, so nothing is kept between scrapes and a cluster gone
// simply stops appearing. The cluster list is replaceable: an extension that
// serves clusters of its own lists them, and only where its list is
// authoritative (it may list none on a replica that does not keep it).
package ops

import (
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

// ClusterState is one cluster as scout_clusters counts it: kind (direct, or
// what an extension calls its own) and status (its health check's result).
type ClusterState struct {
	Kind, Status string
}

// ClusterLister lists the clusters to count.
type ClusterLister func() []ClusterState

var lister atomic.Pointer[ClusterLister]

// SetClusterLister replaces the clusters scout_clusters counts; nil restores
// the process's default (ClusterSources.Clusters).
func SetClusterLister(l ClusterLister) {
	if l == nil {
		lister.Store(nil)
		return
	}
	lister.Store(&l)
}

// ClusterSources are the owners a ClusterCollector reads; any may be nil.
type ClusterSources struct {
	// Clusters is the default list (the free core: its kubeconfig clusters).
	Clusters ClusterLister
	// Subscriptions counts open subscriptions per cluster id.
	Subscriptions func() map[string]int
	// CacheBytes sums cached object bytes per cluster id.
	CacheBytes func() map[string]int64
}

var (
	clustersDesc = prometheus.NewDesc("scout_clusters",
		"Clusters this process knows, by kind and status (counted when scraped).", []string{"kind", "status"}, nil)
	subscriptionsDesc = prometheus.NewDesc("scout_subscriptions_active",
		"Open subscriptions on this replica, by cluster name (counted when scraped).", []string{TargetClusterLabel}, nil)
	cacheBytesByClusterDesc = prometheus.NewDesc("scout_informer_cache_bytes_by_cluster",
		"Wire bytes of the compact objects informer caches hold, by cluster name (counted when scraped).", []string{TargetClusterLabel}, nil)
)

// NewClusterCollector reports the cluster metrics from sources.
func NewClusterCollector(sources ClusterSources) prometheus.Collector {
	return &clusterCollector{sources: sources}
}

type clusterCollector struct{ sources ClusterSources }

func (c *clusterCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- clustersDesc
	ch <- subscriptionsDesc
	ch <- cacheBytesByClusterDesc
}

func (c *clusterCollector) Collect(ch chan<- prometheus.Metric) {
	list := c.sources.Clusters
	if l := lister.Load(); l != nil {
		list = *l
	}
	if list != nil {
		counts := map[ClusterState]int{}
		for _, state := range list() {
			counts[state]++
		}
		for state, n := range counts {
			ch <- prometheus.MustNewConstMetric(clustersDesc, prometheus.GaugeValue, float64(n), state.Kind, state.Status)
		}
	}
	if c.sources.Subscriptions != nil {
		for name, n := range byName(c.sources.Subscriptions()) {
			ch <- prometheus.MustNewConstMetric(subscriptionsDesc, prometheus.GaugeValue, float64(n), name)
		}
	}
	if c.sources.CacheBytes != nil {
		for name, n := range byName(c.sources.CacheBytes()) {
			ch <- prometheus.MustNewConstMetric(cacheBytesByClusterDesc, prometheus.GaugeValue, float64(n), name)
		}
	}
}

// byName re-keys per-id counts by cluster name; two ids of one name (a name
// the namer has not caught up with) add up instead of colliding.
func byName[N int | int64](byID map[string]N) map[string]N {
	out := make(map[string]N, len(byID))
	for id, n := range byID {
		out[ClusterName(id)] += n
	}
	return out
}

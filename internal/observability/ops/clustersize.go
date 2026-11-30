// clustersize.go samples how large each cluster is — nodes, pods, namespaces —
// on a slow interval, whether or not anyone has it open: one LIST with limit=1
// per resource, whose remainingItemCount gives the total. The memory a replica
// spends on a cluster reads against this number. One process samples (the
// free core's only replica, an extension's leader); a cluster that stops
// answering or leaves loses its series instead of keeping a stale size.
package ops

import (
	"context"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// SizedResources are the resources a cluster's size is counted in.
var SizedResources = []string{"nodes", "pods", "namespaces"}

var clusterSize = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "scout_cluster_size",
	Help: "Objects in a cluster by resource (nodes, pods, namespaces), sampled on an interval by one process; exact to the server's remainingItemCount.",
}, []string{TargetClusterLabel, "resource"})

// ClusterSizeCounter counts resource in clusterID with Scout's own credential.
type ClusterSizeCounter func(ctx context.Context, clusterID, resource string) (int64, error)

// ClusterSizeSampler samples clusterSize on an interval.
type ClusterSizeSampler struct {
	interval time.Duration
	timeout  time.Duration
	clusters func() []string
	count    ClusterSizeCounter
	log      *logpkg.Logger

	mu sync.Mutex
	// labels set on the last pass, so a pass removes the series it no longer
	// sets: a cluster gone or not answering, a renamed one's old name.
	set map[[2]string]struct{}
}

// NewClusterSizeSampler samples the clusters clusters lists every interval,
// giving each count up to timeout.
func NewClusterSizeSampler(interval, timeout time.Duration, clusters func() []string, count ClusterSizeCounter, log *logpkg.Logger) *ClusterSizeSampler {
	return &ClusterSizeSampler{
		interval: interval, timeout: timeout, clusters: clusters, count: count, log: log,
		set: map[[2]string]struct{}{},
	}
}

// emptyRetry is how soon a pass that found no cluster runs again: a new
// leader's cluster list fills in shortly after it starts, and a full interval
// without sizes would follow every change of leader.
const emptyRetry = 30 * time.Second

// Run samples at once and then every interval until ctx ends; it then removes
// every series it set (another process may be the sampler now).
func (s *ClusterSizeSampler) Run(ctx context.Context) {
	defer s.clear()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		next := s.interval
		if s.Sample(ctx) == 0 {
			next = min(s.interval, emptyRetry)
		}
		timer.Reset(next)
	}
}

// Sample runs one pass: every listed cluster, one resource at a time, and
// returns how many clusters it listed. A cluster whose first count fails is
// not asked for the rest in this pass (a dead cluster would cost a timeout
// per resource).
func (s *ClusterSizeSampler) Sample(ctx context.Context) int {
	seen := map[[2]string]struct{}{}
	clusters := s.clusters()
	for _, id := range clusters {
		name := ClusterName(id)
		for _, resource := range SizedResources {
			if ctx.Err() != nil {
				// Cut short: keep what this pass set too, so clear removes it.
				s.mu.Lock()
				for key := range seen {
					s.set[key] = struct{}{}
				}
				s.mu.Unlock()
				return len(clusters)
			}
			countCtx, cancel := context.WithTimeout(ctx, s.timeout)
			n, err := s.count(countCtx, id, resource)
			cancel()
			if err != nil {
				s.log.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{
					"cluster_id": id, "resource": resource, "error": err.Error(),
				}).Debug("Cluster size not sampled")
				break
			}
			key := [2]string{name, resource}
			seen[key] = struct{}{}
			clusterSize.WithLabelValues(name, resource).Set(float64(n))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.set {
		if _, ok := seen[key]; !ok {
			clusterSize.DeleteLabelValues(key[0], key[1])
		}
	}
	s.set = seen
	return len(clusters)
}

func (s *ClusterSizeSampler) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.set {
		clusterSize.DeleteLabelValues(key[0], key[1])
	}
	s.set = map[[2]string]struct{}{}
}

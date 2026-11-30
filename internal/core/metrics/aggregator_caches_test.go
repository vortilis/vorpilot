// aggregator_caches_test.go — the node aggregator's raw poll caches
// hold exactly the last poll. They used to only grow: every pod a Deployment
// ever had kept its metrics, and each one its poll's whole PodMetricsList.
package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

func cachePodMetrics(name string) *metricsv1beta1.PodMetrics {
	return &metricsv1beta1.PodMetrics{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name}}
}

func cacheNodeMetrics(name string) *metricsv1beta1.NodeMetrics {
	return &metricsv1beta1.NodeMetrics{ObjectMeta: metav1.ObjectMeta{Name: name}, Usage: corev1.ResourceList{}}
}

func cacheKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

func TestUpdateMetricsCaches_HoldOnlyTheLastPoll(t *testing.T) {
	agg, err := NewTestAggregator("caches", newTestLogger(t))
	require.NoError(t, err)

	agg.updateMetricsCaches(
		[]*metricsv1beta1.PodMetrics{cachePodMetrics("a"), cachePodMetrics("b")},
		[]*metricsv1beta1.NodeMetrics{cacheNodeMetrics("n1"), cacheNodeMetrics("n2")},
	)
	agg.updateMetricsCaches(
		[]*metricsv1beta1.PodMetrics{cachePodMetrics("a")},
		[]*metricsv1beta1.NodeMetrics{cacheNodeMetrics("n1")},
	)
	assert.ElementsMatch(t, []string{"default/a"}, cacheKeys(agg.podMetricsCache), "a vanished pod keeps no metrics")
	assert.ElementsMatch(t, []string{"n1"}, cacheKeys(agg.nodeMetricsUsageCache))

	agg.updateMetricsCaches(nil, nil)
	assert.Empty(t, agg.podMetricsCache, "an empty poll empties the cache")
	assert.Empty(t, agg.nodeMetricsUsageCache)
}

func TestInvalidateUsageCache_DropsThePodMetrics(t *testing.T) {
	agg, err := NewTestAggregator("caches-invalidate", newTestLogger(t))
	require.NoError(t, err)
	agg.updateMetricsCaches([]*metricsv1beta1.PodMetrics{cachePodMetrics("a")}, []*metricsv1beta1.NodeMetrics{cacheNodeMetrics("n1")})

	agg.invalidateUsageCache()
	assert.Empty(t, agg.podMetricsCache)
	assert.Empty(t, agg.nodeMetricsUsageCache)
}

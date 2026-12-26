// pod_memory.go — the memory of a set of pods over time: at each point, the
// most they used together since the point before.
//
// Adding up the peak of every pod seen since then counts the pods of a rollout,
// or the runs of a CronJob, as if they had all lived at once. So the sum is
// taken at moments within the step, over the pods that are there at each, and
// the largest sum is the point. A run that fits between two such moments is in
// none of the sums; a point is therefore never below the peak of the largest
// single pod. What stays low is several such runs at the same time.
//
// "There" needs care: a series that ended may be returned for minutes, and
// only some stores mark its end. The age of its last sample tells, and how old
// that may be follows from how often the store scrapes (measureScrapeInterval).
package metricsstore

import (
	"context"
	"fmt"
	"math"
	"time"
)

const (
	podMemory = "container_memory_working_set_bytes"

	// momentsPerStep: how many sums make one point. The query grows with it.
	momentsPerStep = 12
	// minMoment: moments are at least this far apart.
	minMoment = 30 * time.Second
	// scrapeSlack: a sample may be this much older than the scrape interval:
	// the kubelet reads the cgroups on a cycle of its own.
	scrapeSlack = 20 * time.Second

	anyContainer = podMemory + `{container!="",container!="POD"}`
	// scrapeInterval is the seconds between two samples of a container that was
	// there ten minutes ago and still is: a short run has fewer samples, and a
	// cluster may have more of those than of anything else. The middle one of
	// all; two scrapers writing the same series make it shorter than it is.
	scrapeInterval = `600 / quantile(0.5, count_over_time(` + anyContainer + `[10m]) and ` +
		anyContainer + ` and ` + anyContainer + ` offset 10m)`
)

// measureScrapeInterval asks the store how often it scrapes containers; 0 when
// it does not say (no containers, a store that has just started).
func measureScrapeInterval(ctx context.Context, query Querier, endpoint Endpoint) time.Duration {
	samples, err := query.Query(ctx, endpoint, scrapeInterval)
	if err != nil || len(samples) != 1 || !(samples[0].Value > 0) || math.IsInf(samples[0].Value, 0) {
		return 0
	}
	return time.Duration(samples[0].Value * float64(time.Second)).Round(time.Second)
}

// podMemoryQuery is the memory of the selected pods; the matchers are
// podQueries'. Each labeling is folded on its own before the two are joined:
// VictoriaMetrics refuses a week of a busy CronJob otherwise.
func podMemoryQuery(namespace, pods, containers, podCgroup string, w historyWindow) string {
	moment := min(w.r.Step, max(minMoment, w.r.Step/momentsPerStep))
	byPod := func(window time.Duration) string {
		peak := func(labels, matchers string) string {
			return inNamespace(podMemory, namespace, matchers, func(selector string) string {
				return `max by (` + labels + `) (max_over_time(` + selector + `[` + promDuration(window) + `]))`
			})
		}
		// The pod cgroup holds what the containers do: only for a pod without them.
		return `sum by (pod) ` + peak("pod, container", containers) + ` or ` + peak("pod", podCgroup)
	}
	return fmt.Sprintf(`max(max_over_time(sum((%s) and %s)[%s:%s]) or label_replace(max(%s), "x", "1", "", ""))`,
		byPod(max(moment, w.sampleAge)), podsThere(namespace, pods, w), w.peakWindow, promDuration(moment),
		byPod(max(w.r.Step, w.sampleAge)))
}

// podsThere selects the pods with a sample no older than w.sampleAge.
// VictoriaMetrics has a function for it that also stops at the mark of a
// series' end; its timestamp() does not.
func podsThere(namespace, pods string, w historyWindow) string {
	if pods == "" {
		pods = `pod!=""`
	}
	if w.kind == KindVictoriaMetrics {
		return inNamespace(podMemory, namespace, pods, func(selector string) string {
			return `max by (pod) (default_rollup(` + selector + `[` + promDuration(w.sampleAge) + `]))`
		})
	}
	return `(` + inNamespace(podMemory, namespace, pods, func(selector string) string {
		return `max by (pod) (timestamp(` + selector + `))`
	}) + fmt.Sprintf(` > time() - %d)`, w.sampleAge/time.Second)
}

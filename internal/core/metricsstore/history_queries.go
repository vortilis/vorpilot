// history_queries.go — the range queries of one usage history and
// the assembly of their answers. Scout builds every query from the object
// (Target, its pod set, its node's matcher); no client PromQL is ever run.
//
//   - Containers (cAdvisor): `max by (pod, container)` before the sum, so a
//     kubelet scraped twice is not counted twice; memory is the peak since the
//     point before (pod_memory.go): a 7-day step of 84 minutes would otherwise
//     skip the spikes before an OOM. A pod with no container series — a
//     sandbox such as gVisor shows only its pod and pause cgroups — is read
//     from its pod cgroup, which then includes the sandbox's own overhead
//     (podUsage).
//   - Namespace: a series scraped with honor_labels false carries the pod's
//     namespace in exported_namespace and the scrape's own in namespace; both
//     labelings are read (inNamespace), or a claim or pod of the same name in
//     the scrape's namespace would be returned instead.
//   - kube-state-metrics (KSM), when the store has it for these pods:
//     requests / limits over time of the pods that held them (Pending,
//     Running), native sidecars included when KSM says which init containers
//     keep running; restart counters and the OOM reason. A KSM scraped with
//     honor_labels false names its own pod in `pod`, so nothing matches and
//     the history falls back to the current pods.
//   - Namespace: the pod queries without a pod filter — every pod it had.
//   - Node: the family and matcher the node was resolved by (nodeMatcher).
//   - Cluster: the node family per node series, summed in Go over the nodes
//     this cluster has or had in the window (sumNodes) — a store may scrape
//     hosts outside it.
//   - PVC: kubelet volume stats, max over duplicates (k3s, a claim moved
//     between nodes); the forecast is the slope of free space over
//     ForecastWindow.
package metricsstore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"vortilis.com/vorpilot/internal/config"
)

// Metric names a series of a history.
type Metric int

const (
	MetricCPU Metric = iota + 1
	MetricMemory
	MetricCPURequests
	MetricCPULimits
	MetricMemoryRequests
	MetricMemoryLimits
	MetricFSUsed
	MetricFSCapacity
	MetricPVCUsed
	MetricPVCCapacity
	MetricCPUAllocatable
	MetricMemoryAllocatable
	MetricCost // USD per hour, estimated (node_costs.go)
)

// historyWindow is the evaluation of one history: its range and windows.
type historyWindow struct {
	r          Range
	points     int
	rateWindow string // rate() window: max(RateWindow, step)
	peakWindow string // max_over_time() window: max(step, RateWindow/4)

	rateSeconds int64 // rateWindow in seconds
	ratePoints  int   // how many points after a sample its rate() window reaches

	// Of the store read (forStore).
	kind      Kind
	sampleAge time.Duration // a series with no sample for longer is not there
}

// newHistoryWindow aligns window to its step: about cfg.Points points, the
// step never below MinStep, the end on a step boundary so that every viewer
// of the same object shares one result per step.
func newHistoryWindow(window time.Duration, now time.Time, cfg config.MetricsStoreConfig) historyWindow {
	step := (window / time.Duration(cfg.History.Points)).Truncate(time.Second)
	if step < cfg.History.MinStep {
		step = cfg.History.MinStep
	}
	if step < time.Second {
		step = time.Second
	}
	seconds := int64(step / time.Second)
	end := time.Unix(now.Unix()/seconds*seconds, 0)
	points := int(window / step)
	if points < 1 {
		points = 1
	}
	start := end.Add(-time.Duration(points-1) * step)
	rate := max(cfg.RateWindow, step)
	return historyWindow{
		r: Range{Start: start, End: end, Step: step}, points: points,
		rateWindow: promDuration(rate),
		peakWindow: promDuration(max(step, cfg.RateWindow/4)),

		rateSeconds: int64(rate / time.Second),
		ratePoints:  int((rate + step - 1) / step),
		sampleAge:   cfg.RateWindow / 4, // four scrapes fit a rate window
	}
}

// forStore fits the window's queries to the store they are for.
func (w historyWindow) forStore(src historySource) historyWindow {
	w.kind = src.endpoint.Kind
	if src.scrapeInterval > 0 {
		w.sampleAge = src.scrapeInterval + scrapeSlack
	}
	return w
}

// average is the per-second rate of the counters of selector over the whole
// rate window: a node that was there for a part of the window shows that part
// of its rate, so a replaced node and its replacement add up to one. Written
// as increase() because VictoriaMetrics' rate() divides by the time covered.
func (w historyWindow) average(selector string) string {
	return fmt.Sprintf(`increase(%s[%s]) / %d`, selector, w.rateWindow, w.rateSeconds)
}

// historyQuery is one query of a history.
type historyQuery struct {
	expr string
	// lighter, when set, is asked instead once the store refused expr as too
	// heavy: a coarser answer is better than none.
	lighter string
	// main: its failure fails the history; the others make it partial.
	main bool
	// instant: evaluated once at the end (the forecast), not over the range.
	instant bool
	// into receives the answer.
	into func(*historyAnswers, []RangeSeries, []Sample)
}

// run asks the store; one of the two answers is set.
func (q historyQuery) run(ctx context.Context, query Querier, ep Endpoint, w historyWindow) (series []RangeSeries, samples []Sample, err error) {
	if q.instant {
		samples, err = query.Query(ctx, ep, q.expr)
		return nil, samples, err
	}
	series, err = query.QueryRange(ctx, ep, q.expr, w.r)
	var refused *QueryError
	if q.lighter != "" && errors.As(err, &refused) && tooLarge(refused) {
		// Else the refusal stands: the lighter query has only the rest of the
		// flight, and its running out of time is not the store's silence.
		if lighter, lighterErr := query.QueryRange(ctx, ep, q.lighter, w.r); lighterErr == nil {
			return lighter, nil, nil
		}
	}
	return series, nil, err
}

// historyAnswers collects the answers of one history.
type historyAnswers struct {
	cpu, memory           []RangeSeries
	requests, limits      []RangeSeries
	restarts, oom         []RangeSeries
	fsUsed, fsCapacity    []RangeSeries
	pvcUsed, pvcCapacity  []RangeSeries
	freeSlope, freeBytes  []Sample
	failedMain, failedAux error

	// The cluster's nodes: whose series is whose (usageNodes).
	uname, nodeInfo []RangeSeries

	// Node groups (node_groups.go).
	nodeLabels, allocatable []RangeSeries
	recentLabels            []RangeSeries // the node labels at any time in the rate window
	capacity                []RangeSeries // cpu, memory and GPUs, for the nodes' cost
}

// quoted is a PromQL string literal.
func quoted(s string) string { return strconv.Quote(s) }

// inNamespace selects metric{matchers} in namespace under both labelings,
// each selector passed through wrap (a range function, or nothing), as one
// parenthesized vector.
//
// exported_pod="" leaves out series whose own pod label was renamed by such a
// scrape (kube-state-metrics with honor_labels false names its own pod in
// `pod`): with no pod filter (a namespace) they would all collapse into one
// pod and pass for the namespace's; that KSM counts as absent.
func inNamespace(metric, namespace, matchers string, wrap func(string) string) string {
	exported := metric + `{` + matcherList(`exported_namespace=`+quoted(namespace), `exported_pod=""`, matchers) + `}`
	native := metric + `{` + matcherList(`namespace=`+quoted(namespace), `exported_namespace=""`, `exported_pod=""`, matchers) + `}`
	return "(" + wrap(exported) + " or " + wrap(native) + ")"
}

// matcherList joins the non-empty matchers.
func matcherList(matchers ...string) string {
	kept := matchers[:0:0]
	for _, m := range matchers {
		if m != "" {
			kept = append(kept, m)
		}
	}
	return strings.Join(kept, ",")
}

func plain(selector string) string { return selector }

func rangeFn(fn, window string) func(string) string {
	return func(selector string) string { return fn + "(" + selector + "[" + window + "])" }
}

// podQueries are the queries of a pod or workload whose pods match pattern,
// or of every pod of namespace when pattern is "" — then without restart
// marks: hundreds of containers over a week would mostly hit the series cap
// and draw a wall of marks.
func podQueries(namespace, pattern string, w historyWindow) []historyQuery {
	pods := ""
	if pattern != "" {
		pods = `pod=~` + quoted(pattern)
	}
	containers := matcherList(pods, `container!=""`, `container!="POD"`)
	podCgroup := pods
	if podCgroup == "" {
		podCgroup = `pod!=""`
	}
	podCgroup = matcherList(podCgroup, `container=""`, `image=""`)
	phase := `max by (pod) (` + inNamespace("kube_pod_status_phase", namespace, matcherList(pods, `phase=~"Pending|Running"`), plain) + ` == 1)`
	resources := func(kind string) string {
		resource := matcherList(pods, `resource=~"cpu|memory"`)
		running := `max by (pod, container, resource) (` +
			inNamespace("kube_pod_container_resource_"+kind, namespace, resource, plain) + `) * on (pod) group_left() ` + phase
		sidecars := `max by (pod, container, resource) (` +
			inNamespace("kube_pod_init_container_resource_"+kind, namespace, resource, plain) +
			`) * on (pod, container) group_left() max by (pod, container) (` +
			inNamespace("kube_pod_init_container_info", namespace, matcherList(pods, `restart_policy="Always"`), plain) +
			`) * on (pod) group_left() ` + phase
		return `sum by (resource) (` + running + ` or ` + sidecars + `)`
	}
	queries := []historyQuery{
		{expr: podUsage("container_cpu_usage_seconds_total", namespace, containers, podCgroup, w.average),
			main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.cpu = s }},
		{expr: podMemoryQuery(namespace, pods, containers, podCgroup, w),
			// The sum of every pod's own peak: too high while pods are replaced.
			lighter: podUsage(podMemory, namespace, containers, podCgroup, rangeFn("max_over_time", w.peakWindow)),
			main:    true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.memory = s }},
		{expr: resources("requests"), into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.requests = s }},
		{expr: resources("limits"), into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.limits = s }},
	}
	if pattern == "" {
		return queries
	}
	return append(queries,
		historyQuery{expr: `max by (pod, container) ` + inNamespace("kube_pod_container_status_restarts_total", namespace, pods, plain),
			into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.restarts = s }},
		historyQuery{expr: `max by (pod, container) ` +
			inNamespace("kube_pod_container_status_last_terminated_reason", namespace, matcherList(pods, `reason="OOMKilled"`), plain),
			into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.oom = s }},
	)
}

// podUsage sums metric over the containers of the selected pods, and over the
// pod cgroup of those pods that have no container series. The choice is per
// pod, so a workload or namespace mixing both kinds adds up. The pod cgroup
// holds the same usage as the pod's containers: it must never be added to
// them. image="" (podCgroup) leaves the pause cgroup out; a store that drops
// `image` still counts a pod once, by the max.
func podUsage(metric, namespace, containers, podCgroup string, wrap func(string) string) string {
	byContainer := `max by (pod, container) ` + inNamespace(metric, namespace, containers, wrap)
	byPod := `max by (pod) ` + inNamespace(metric, namespace, podCgroup, wrap)
	return `sum(` + byContainer + ` or (` + byPod + ` unless on (pod) ` + byContainer + `))`
}

// clusterQueries are the queries of the whole cluster: CPU and memory of the
// nodes in family, and the requests of every pod holding resources
// (kube-state-metrics, when there; native sidecars included as for a pod).
//
//   - cAdvisor: summed in PromQL — one series whatever the cluster's size.
//     Its kubelets are this cluster's: with a node index, detection leaves
//     out a store that scrapes another cluster's kubelets; without one that
//     cannot be checked (the node gauges take the same names). A node
//     scraped by two jobs — one with a `node` label, one naming it only in
//     `instance` — counts once: each series is folded to its node (`node`,
//     else `instance`) and the largest kept, as the node gauges do. A
//     job naming it by address only still counts apart. Memory is a peak, and
//     a node replaced since the point before would be added to its
//     replacement: only what is still scraped counts (scraped).
//   - node_exporter: per node series, summed in Go over this cluster's nodes
//     (sumNodes): a store may scrape hosts outside the cluster. Which node a
//     host was is resolved at each point with node_uname_info and
//     kube_node_info, which also tells the nodes that are gone by now. The
//     answer grows with the nodes there were in the window; past
//     MaxResponseBytes the history is too large, whatever the window.
func clusterQueries(family Family, w historyWindow) []historyQuery {
	var queries []historyQuery
	switch family {
	case FamilyCAdvisor:
		queries = []historyQuery{
			{expr: perNodeSum(func(node string) string {
				return w.average(`container_cpu_usage_seconds_total{id="/",` + node + `}`)
			}), main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.cpu = s }},
			{expr: perNodeSum(func(node string) string {
				memory := `container_memory_working_set_bytes{id="/",` + node + `}`
				return `(max_over_time(` + memory + `[` + w.peakWindow + `]) and ` + scraped(memory) + `)`
			}), main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.memory = s }},
		}
	default:
		queries = append(nodeExporterQueries(w),
			historyQuery{expr: unameInfo, main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.uname = s }},
			// Within the rate window, not at the point: a node may live shorter
			// than a step.
			historyQuery{expr: `max by (node, exported_node, internal_ip) (last_over_time(kube_node_info[` + w.rateWindow + `]))`,
				into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.nodeInfo = s }})
	}
	return append(queries, requestsQuery("resource"))
}

// nodeExporterQueries are the CPU and memory of every node_exporter host, one
// series per host.
//
// CPU is the cores less their idle time. A host that joined or left within the
// rate window has idle time for a part of it only, so its cores count for that
// part too (node_time_seconds, the host's clock, says which): else an idle new
// host passes for a busy one. A store without the clock gets whole cores while
// the host is there, and nothing after.
// Summing the modes that are not idle needs no such care, but reads seven
// times the series: too slow for a week of a large cluster.
func nodeExporterQueries(w historyWindow) []historyQuery {
	idle := w.average(`node_cpu_seconds_total{mode="idle"}`)
	cores := `count by (node, instance) (` + idle + `)`
	covered := `clamp_max(max by (node, instance) (` + w.average(`node_time_seconds`) + `), 1)`
	return []historyQuery{
		{expr: `clamp_min((` + cores + ` * ` + covered +
			` or count by (node, instance) (node_cpu_seconds_total{mode="idle"})) - sum by (node, instance) (` + idle + `), 0)`,
			main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.cpu = s }},
		{expr: `max by (node, instance) (node_memory_MemTotal_bytes)` +
			` - min by (node, instance) (min_over_time(node_memory_MemAvailable_bytes[` + w.peakWindow + `]))`,
			main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.memory = s }},
	}
}

// requestsQuery sums the requests of every pod holding resources (Pending,
// Running) by the given labels — "resource", or the node's labels too for each
// node's (exported_node among them, see kubeStateNode).
//
// Grouped by namespace and exported_namespace both: a scrape with
// honor_labels false keeps the pod's namespace in the second. A KSM whose
// own pod label was renamed counts as absent (exported_pod="").
func requestsQuery(by string) historyQuery {
	pod := `namespace, exported_namespace, pod`
	phase := `max by (` + pod + `) (kube_pod_status_phase{phase=~"Pending|Running",exported_pod=""} == 1)`
	running := `max by (` + pod + `, container, ` + by + `) (kube_pod_container_resource_requests{resource=~"cpu|memory",exported_pod=""})` +
		` * on (` + pod + `) group_left() ` + phase
	sidecars := `max by (` + pod + `, container, ` + by + `) (kube_pod_init_container_resource_requests{resource=~"cpu|memory",exported_pod=""})` +
		` * on (` + pod + `, container) group_left() max by (` + pod + `, container) ` +
		`(kube_pod_init_container_info{restart_policy="Always",exported_pod=""}) * on (` + pod + `) group_left() ` + phase
	return historyQuery{expr: `sum by (` + by + `) (` + running + ` or ` + sidecars + `)`,
		into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.requests = s }}
}

// scraped selects the targets of selector's series that the store still scrapes.
// `up` says so through a failed scrape, when the series itself may be marked as
// ended, and goes as soon as the target does. Where a target's `up` does not
// carry the labels of its samples (relabelled apart, not stored) the series
// itself has to do.
func scraped(selector string) string {
	const target = `on (job, instance, node) `
	return target + `(up or (` + selector + ` unless on (job) (` + selector + ` and ` + target + `up)))`
}

// perNodeSum sums expr, given the matcher of the `node` label, over nodes, one
// value per node: series with a `node` label as they are, the others with
// `node` taken from their `instance`, then the largest per node.
func perNodeSum(expr func(node string) string) string {
	return `sum(max by (node) (` + expr(`node!=""`) +
		` or label_replace(` + expr(`node=""`) + `, "node", "$1", "instance", "(.*)")))`
}

// clusterNodeOf gives the node of this cluster behind a series at each point,
// "" for a host outside it: a node it has now, or one kube-state-metrics knew in
// the window. Without an index (the base identity may not list nodes) only
// series that carry a `node` label count: a bare host could be anyone's.
func clusterNodeOf(answers *historyAnswers, index *nodeIndex, w historyWindow) func(map[string]string) func(int) string {
	if index == nil {
		return func(labels map[string]string) func(int) string {
			node := labels["node"]
			return func(int) string { return node }
		}
	}
	had := make(map[string]bool)
	for _, s := range answers.nodeInfo {
		had[kubeStateNode(s.Labels)] = true
	}
	return newUsageNodes(answers.uname, answers.nodeInfo, func(node string) bool { return had[node] }, index, w).of
}

// sumNodes adds up per-node series point by point over the nodes nodeOf names.
// A node scraped twice counts once (its larger value). A point is a gap only
// when no node has a value there.
func sumNodes(series []RangeSeries, nodeOf func(map[string]string) func(int) string, w historyWindow) []float64 {
	sum := w.empty()
	for _, nodeValues := range layOut(series, w, nodeOf) {
		for i, v := range nodeValues {
			switch {
			case math.IsNaN(v):
			case math.IsNaN(sum[i]):
				sum[i] = v
			default:
				sum[i] += v
			}
		}
	}
	return sum
}

// nodeQueries are the queries of a node covered by a result of family.
func nodeQueries(family Family, matcher nodeMatcher, w historyWindow) []historyQuery {
	var queries []historyQuery
	if m := matcher.cpuMem; m != "" {
		var cpu, memory string
		switch family {
		case FamilyCAdvisor:
			cpu = `max(rate(container_cpu_usage_seconds_total{id="/",` + m + `}[` + w.rateWindow + `]))`
			memory = `max(max_over_time(container_memory_working_set_bytes{id="/",` + m + `}[` + w.peakWindow + `]))`
		default:
			idle := `node_cpu_seconds_total{mode="idle",` + m + `}`
			// Not the cluster's formula: there a node counts for the part of the
			// window it was there, here the question is how busy it was then.
			clock := `max(rate(node_time_seconds{` + m + `}[` + w.rateWindow + `]))`
			cpu = `clamp_min(count(count by (cpu) (` + idle + `)) - sum(max by (cpu) (rate(` + idle + `[` + w.rateWindow + `])))` +
				` / (clamp_max(` + clock + `, 1) or vector(1)), 0)`
			memory = `max(node_memory_MemTotal_bytes{` + m + `}) - min(min_over_time(node_memory_MemAvailable_bytes{` + m + `}[` + w.peakWindow + `]))`
		}
		queries = append(queries,
			historyQuery{expr: cpu, main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.cpu = s }},
			historyQuery{expr: memory, main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.memory = s }},
		)
	}
	if m := matcher.fs; m != "" {
		fs := m + `,mountpoint=` + quoted(matcher.mount)
		size := `max(node_filesystem_size_bytes{` + fs + `})`
		queries = append(queries,
			historyQuery{expr: size + ` - min(min_over_time(node_filesystem_avail_bytes{` + fs + `}[` + w.peakWindow + `]))`,
				into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.fsUsed = s }},
			historyQuery{expr: size, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.fsCapacity = s }},
		)
	}
	return queries
}

// pvcQueries are the queries of one claim.
func pvcQueries(namespace, claim string, w historyWindow, forecastWindow time.Duration) []historyQuery {
	match := `persistentvolumeclaim=` + quoted(claim)
	free := `max(` + inNamespace("kubelet_volume_stats_available_bytes", namespace, match, plain) + `)`
	return []historyQuery{
		{expr: `max(` + inNamespace("kubelet_volume_stats_used_bytes", namespace, match, plain) + `)`,
			main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.pvcUsed = s }},
		{expr: `max(` + inNamespace("kubelet_volume_stats_capacity_bytes", namespace, match, plain) + `)`,
			main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.pvcCapacity = s }},
		{expr: `deriv(` + free + `[` + promDuration(forecastWindow) + `:` + promDuration(max(w.r.Step, time.Minute)) + `])`,
			instant: true, into: func(a *historyAnswers, _ []RangeSeries, s []Sample) { a.freeSlope = s }},
		{expr: free, instant: true, into: func(a *historyAnswers, _ []RangeSeries, s []Sample) { a.freeBytes = s }},
	}
}

// runQueries runs queries at once. Each answer lands through its into, under
// a lock; the first failure of a main query and of the others are kept.
func runQueries(ctx context.Context, query Querier, ep Endpoint, w historyWindow, queries []historyQuery) *historyAnswers {
	answers := &historyAnswers{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, q := range queries {
		wg.Add(1)
		go func(q historyQuery) {
			defer wg.Done()
			series, samples, err := q.run(ctx, query, ep, w)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil && q.main:
				if answers.failedMain == nil {
					answers.failedMain = err
				}
			case err != nil:
				if answers.failedAux == nil {
					answers.failedAux = err
				}
			default:
				q.into(answers, series, samples)
			}
		}(q)
	}
	wg.Wait()
	return answers
}

// values lays series on the window's points; a point with no value is NaN.
// Several series (should a query not aggregate them away) keep the largest.
func values(series []RangeSeries, w historyWindow) []float64 {
	out := w.empty()
	for _, s := range series {
		for _, p := range s.Points {
			if i, ok := w.index(p.T); ok && (math.IsNaN(out[i]) || p.V > out[i]) {
				out[i] = p.V
			}
		}
	}
	return out
}

// empty is a series of the window without a value.
func (w historyWindow) empty() []float64 {
	out := make([]float64, w.points)
	for i := range out {
		out[i] = math.NaN()
	}
	return out
}

// index is the point of the window a Unix time falls on.
func (w historyWindow) index(t float64) (int, bool) {
	i := int(math.Round((t - float64(w.r.Start.Unix())) / w.r.Step.Seconds()))
	return i, i >= 0 && i < w.points
}

// byResource splits a `sum by (resource)` answer into cpu and memory.
func byResource(series []RangeSeries) (cpu, memory []RangeSeries) {
	for _, s := range series {
		switch s.Labels["resource"] {
		case "cpu":
			cpu = append(cpu, s)
		case "memory":
			memory = append(memory, s)
		}
	}
	return cpu, memory
}

// RestartEvent is one container restart within a history.
type RestartEvent struct {
	At        time.Time
	Pod       string
	Container string
	OOM       bool // the termination before it was an OOM kill
}

type containerKey struct{ pod, container string }

// restartEvents turns restart counters into events: a rise between two
// points of one series is a restart at the later point. The first point of a
// series is its base, not a restart — a series that only appears mid-window
// (a new pod, or KSM restarting) has nothing before it to rise from;
// a fall (a counter reset) is not a restart either. A restart is an
// OOM when the OOM reason series of that container is 1 at the same point.
// The newest maxEvents are kept.
func restartEvents(counters, oom []RangeSeries, maxEvents int) []RestartEvent {
	oomAt := make(map[containerKey]map[float64]bool, len(oom))
	for _, s := range oom {
		key := containerKey{s.Labels["pod"], s.Labels["container"]}
		for _, p := range s.Points {
			if p.V >= 1 {
				if oomAt[key] == nil {
					oomAt[key] = make(map[float64]bool)
				}
				oomAt[key][p.T] = true
			}
		}
	}
	var events []RestartEvent
	for _, s := range counters {
		key := containerKey{s.Labels["pod"], s.Labels["container"]}
		for i := 1; i < len(s.Points); i++ {
			if s.Points[i].V > s.Points[i-1].V {
				at := s.Points[i].T
				events = append(events, RestartEvent{
					At: unixSeconds(at), Pod: key.pod, Container: key.container, OOM: oomAt[key][at],
				})
			}
		}
	}
	sort.Slice(events, func(i, j int) bool { return events[i].At.After(events[j].At) })
	if len(events) > maxEvents {
		events = events[:maxEvents]
	}
	return events
}

func unixSeconds(t float64) time.Time {
	return time.Unix(0, int64(t*float64(time.Second)))
}

// forecast is the time until a claim is full: free space over the speed it
// shrinks at, when it shrinks and fills within horizon.
func forecast(slope, free []Sample, horizon time.Duration) (time.Duration, bool) {
	if len(slope) == 0 || len(free) == 0 || slope[0].Value >= 0 || free[0].Value <= 0 {
		return 0, false
	}
	seconds := free[0].Value / -slope[0].Value
	if seconds > horizon.Seconds() {
		return 0, false
	}
	return time.Duration(seconds * float64(time.Second)), true
}

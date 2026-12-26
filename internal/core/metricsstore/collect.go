// collect.go — one collection from a known store: node CPU and memory (one
// family), node disk, PVC fill, assembled per node of THIS cluster.
//
// Families (measured on a live cluster):
//   - cAdvisor root cgroup (`id="/"`) matches kubelet /stats/summary exactly
//     — summary is built from the same cgroup — so it is tried first; but
//     kube-prometheus-stack drops these series (cAdvisorMetricRelabelings);
//   - node_exporter then: CPU as cores minus idle (one series per core and
//     only the idle mode, not every mode — cheap on a thousand nodes), memory
//     as MemTotal − MemAvailable;
//   - disk is node_exporter only: the filesystem of /var/lib/kubelet (what
//     kubelet reports as nodefs), else /;
//   - PVC fill is kubelet volume stats, kept only for claims mounted on this
//     cluster's nodes (a store may hold other clusters). k3s serves them twice
//     (kubelet and the API server share one process and registry), hence max
//     by claim; a scrape that renamed the claim's namespace to
//     exported_namespace (target label `namespace`, honor_labels false) is
//     read by exported_namespace — otherwise every claim would land in the
//     scrape's namespace and be shown to whoever may read that one.
//   - "the store has the PVC family" means it scrapes this cluster's kubelets
//     (kubelet_node_name), not that some claim exists: a cluster without PVCs
//     still takes its nodes from the store.
//
// Freshness is the sample's own time (timestamp()), not the evaluation time
// an instant query reports.
package metricsstore

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"
)

const (
	cadvisorCPU = `sum by (node, instance) (rate(container_cpu_usage_seconds_total{id="/"}[%s]))`
	cadvisorMem = `sum by (node, instance) (container_memory_working_set_bytes{id="/"})`
	cadvisorTS  = `max by (node, instance) (timestamp(container_memory_working_set_bytes{id="/"}))`

	// The idle time is over the part of the window the host was there
	// (node_time_seconds, its clock, says which part), else a host that has
	// just joined looks busy. Without the clock, over the whole window.
	nodeExporterCPU = `count by (node, instance) (node_cpu_seconds_total{mode="idle"})` +
		` - sum by (node, instance) (rate(node_cpu_seconds_total{mode="idle"}[%[1]s]))` +
		` / (clamp_max(max by (node, instance) (rate(node_time_seconds[%[1]s])), 1)` +
		` or clamp_max(count by (node, instance) (node_cpu_seconds_total{mode="idle"}), 1))`
	nodeExporterMem = `sum by (node, instance) (node_memory_MemTotal_bytes - node_memory_MemAvailable_bytes)`
	nodeExporterTS  = `max by (node, instance) (timestamp(node_memory_MemAvailable_bytes))`

	unameInfo = `max by (node, instance, nodename) (node_uname_info)`

	fsMounts = `mountpoint=~"/var/lib/kubelet|/"`
	fsSize   = `max by (node, instance, mountpoint) (node_filesystem_size_bytes{` + fsMounts + `})`
	fsAvail  = `max by (node, instance, mountpoint) (node_filesystem_avail_bytes{` + fsMounts + `})`
	fsTS     = `max by (node, instance) (timestamp(node_filesystem_avail_bytes{` + fsMounts + `}))`

	kubeletNodes = `max by (node, instance) (kubelet_node_name)`
	pvcLabels    = `namespace, exported_namespace, persistentvolumeclaim, node, instance`
	pvcUsed      = `max by (` + pvcLabels + `) (kubelet_volume_stats_used_bytes)`
	pvcCapacity  = `max by (` + pvcLabels + `) (kubelet_volume_stats_capacity_bytes)`

	kubeletMount = "/var/lib/kubelet"
)

// collector runs the queries of one collection.
type collector struct {
	query      Querier
	endpoint   Endpoint
	rateWindow string
	staleAfter time.Duration
	now        func() time.Time
	// nodes is this cluster's node index; nil when the nodes are unknown.
	nodes *nodeIndex
	// reloadNodes rebuilds the index when a series names a node the index
	// does not know (a node added since); nil when a rebuild is not due.
	reloadNodes func(context.Context) (*nodeIndex, error)
	// onFutileRebuild, when set, is told that a rebuild left misses, so the
	// next rebuilds wait (store.go rebuildDue).
	onFutileRebuild func()
}

// familyQueries is the CPU / memory / freshness triple of one family.
type familyQueries struct {
	family         Family
	cpu, mem, time string
}

// rawSamples are the answers of one collection before node resolution.
type rawSamples struct {
	family                  Family
	cpu, mem, cpuMemTime    []Sample
	uname                   []Sample
	fsSize, fsAvail, fsTime []Sample
	kubelets                []Sample
	pvcUsed, pvcCapacity    []Sample
}

// collect runs one collection. preferred is the family found last time
// (FamilyNone: cAdvisor first); the other is tried when it covers nothing,
// so a store whose scrape config changed keeps working. It returns the node
// index it used, rebuilt or not.
func (c *collector) collect(ctx context.Context, preferred Family) (*Result, *nodeIndex, error) {
	raw, err := c.queryAll(ctx, preferred)
	if err != nil {
		return nil, c.nodes, err
	}
	resolver := newNodeResolver(raw.uname, c.nodes)
	result := c.assemble(raw, resolver)
	if resolver.missed && c.reloadNodes != nil {
		// Best effort: a node still unknown stays with kubelet.
		if rebuilt, loadErr := c.reloadNodes(ctx); loadErr == nil {
			c.nodes = rebuilt
			again := newNodeResolver(raw.uname, rebuilt)
			result = c.assemble(raw, again)
			if again.missed && c.onFutileRebuild != nil {
				c.onFutileRebuild()
			}
		}
	}
	return result, c.nodes, nil
}

func (c *collector) families(preferred Family) []familyQueries {
	cadvisor := familyQueries{FamilyCAdvisor, fmt.Sprintf(cadvisorCPU, c.rateWindow), cadvisorMem, cadvisorTS}
	nodeExporter := familyQueries{FamilyNodeExporter, fmt.Sprintf(nodeExporterCPU, c.rateWindow), nodeExporterMem, nodeExporterTS}
	if preferred == FamilyNodeExporter {
		return []familyQueries{nodeExporter, cadvisor}
	}
	return []familyQueries{cadvisor, nodeExporter}
}

// queryAll runs every query; any failure fails the collection — a store
// that answers some queries and not others is not one to trust for any.
func (c *collector) queryAll(ctx context.Context, preferred Family) (*rawSamples, error) {
	raw := &rawSamples{}
	run := func(expr string, into *[]Sample) error {
		samples, err := c.query.Query(ctx, c.endpoint, expr)
		if err != nil {
			return err
		}
		*into = samples
		return nil
	}
	for _, family := range c.families(preferred) {
		var cpu, mem []Sample
		if err := run(family.cpu, &cpu); err != nil {
			return nil, err
		}
		if err := run(family.mem, &mem); err != nil {
			return nil, err
		}
		if len(cpu) == 0 || len(mem) == 0 {
			continue
		}
		raw.family, raw.cpu, raw.mem = family.family, cpu, mem
		if err := run(family.time, &raw.cpuMemTime); err != nil {
			return nil, err
		}
		break
	}
	for _, step := range []struct {
		expr string
		into *[]Sample
	}{
		{unameInfo, &raw.uname},
		{fsSize, &raw.fsSize}, {fsAvail, &raw.fsAvail}, {fsTS, &raw.fsTime},
		{kubeletNodes, &raw.kubelets},
		{pvcUsed, &raw.pvcUsed}, {pvcCapacity, &raw.pvcCapacity},
	} {
		if err := run(step.expr, step.into); err != nil {
			return nil, err
		}
	}
	return raw, nil
}

// assemble resolves the answers to this cluster's nodes and builds the result.
func (c *collector) assemble(raw *rawSamples, resolver *nodeResolver) *Result {
	now := c.now()
	result := &Result{
		Status: StatusStore, Endpoint: c.endpoint, CPUMemoryFamily: raw.family,
		Nodes: make(map[string]NodeUsage), CollectedAt: now, nodeMatchers: make(map[string]nodeMatcher),
	}

	cpu := byNode(raw.cpu, resolver)
	mem := byNode(raw.mem, resolver)
	cpuMemFresh := c.freshness(raw.cpuMemTime, resolver, now)
	cpuMatchers := matchersByNode(raw.cpu, resolver)
	for node, cores := range cpu {
		bytes, ok := mem[node]
		if !ok {
			continue
		}
		// The matcher is kept for a node with old samples too: its history is
		// what someone looks at when it went quiet.
		matcher := result.nodeMatchers[node]
		matcher.cpuMem = cpuMatchers[node]
		result.nodeMatchers[node] = matcher
		if !cpuMemFresh(node) {
			continue
		}
		usage := result.Nodes[node]
		usage.CPUNanoCores, usage.MemoryBytes, usage.HasCPUMemory = toUint(cores*1e9), toUint(bytes), true
		result.Nodes[node] = usage
	}

	size := byNodeMount(raw.fsSize, resolver)
	avail := byNodeMount(raw.fsAvail, resolver)
	fsFresh := c.freshness(raw.fsTime, resolver, now)
	fsMatchers := matchersByNode(raw.fsAvail, resolver)
	for node, mounts := range size {
		mount := "/"
		if _, ok := mounts[kubeletMount]; ok {
			mount = kubeletMount
		}
		capacity := mounts[mount]
		free, ok := avail[node][mount]
		if !ok || capacity <= 0 || free > capacity {
			continue
		}
		matcher := result.nodeMatchers[node]
		matcher.fs, matcher.mount = fsMatchers[node], mount
		result.nodeMatchers[node] = matcher
		if !fsFresh(node) {
			continue
		}
		usage := result.Nodes[node]
		usage.FSCapacityBytes, usage.FSUsedBytes, usage.HasFS = toUint(capacity), toUint(capacity-free), true
		result.Nodes[node] = usage
	}

	result.PVCFamily = len(byNode(raw.kubelets, resolver)) > 0
	result.PVCs = pvcUsage(raw.pvcUsed, raw.pvcCapacity, resolver)
	if len(raw.pvcUsed) > 0 && len(result.PVCs) == 0 {
		// Volume series exist but none resolves to this cluster's nodes: the
		// client must not take "no PVCs" from the store.
		result.PVCFamily = false
	}
	result.foreignKubelets = foreignKubelets(raw.kubelets, resolver)
	return result
}

// foreignKubelets counts the distinct kubelets that name a node outside this
// cluster's index. Kubelets, not node_exporter hosts: a store may scrape
// machines outside Kubernetes, but a kubelet of another cluster means the
// store holds that cluster. Zero without an index.
func foreignKubelets(kubelets []Sample, resolver *nodeResolver) int {
	if resolver.index == nil {
		return 0
	}
	foreign := make(map[string]bool)
	for _, sample := range kubelets {
		if name, ok := resolver.candidate(sample.Labels); ok && !resolver.index.names[name] {
			foreign[name] = true
		}
	}
	return len(foreign)
}

// byNode keeps one value per resolved node. Two series resolving to one node
// (a duplicate scrape of it) keep the larger value: usage is never additive
// across scrapes of the same node.
func byNode(samples []Sample, resolver *nodeResolver) map[string]float64 {
	values := make(map[string]float64, len(samples))
	for _, sample := range samples {
		node, ok := resolver.resolve(sample.Labels)
		if !ok {
			continue
		}
		if current, seen := values[node]; !seen || sample.Value > current {
			values[node] = sample.Value
		}
	}
	return values
}

// matchersByNode gives, per resolved node, the label matcher of the series it
// resolved by: its `node` label when it has one (stable), else its `instance`
// A node seen through both keeps the `node` matcher.
func matchersByNode(samples []Sample, resolver *nodeResolver) map[string]string {
	matchers := make(map[string]string, len(samples))
	for _, sample := range samples {
		node, ok := resolver.resolve(sample.Labels)
		if !ok {
			continue
		}
		if value := sample.Labels["node"]; value != "" {
			matchers[node] = labelMatcher("node", value)
		} else if _, seen := matchers[node]; !seen && sample.Labels["instance"] != "" {
			matchers[node] = labelMatcher("instance", sample.Labels["instance"])
		}
	}
	return matchers
}

// labelMatcher renders name="value" with value quoted as a PromQL string.
func labelMatcher(name, value string) string {
	return name + "=" + strconv.Quote(value)
}

func byNodeMount(samples []Sample, resolver *nodeResolver) map[string]map[string]float64 {
	values := make(map[string]map[string]float64)
	for _, sample := range samples {
		node, ok := resolver.resolve(sample.Labels)
		if !ok {
			continue
		}
		mount := sample.Labels["mountpoint"]
		if values[node] == nil {
			values[node] = make(map[string]float64, 2)
		}
		if current, seen := values[node][mount]; !seen || sample.Value > current {
			values[node][mount] = sample.Value
		}
	}
	return values
}

// freshness returns whether a node's newest sample is within staleAfter. A
// store that returned no timestamps at all (or none for this node) is not
// second-guessed: an absent series is already absent from the data.
func (c *collector) freshness(samples []Sample, resolver *nodeResolver, now time.Time) func(string) bool {
	newest := byNode(samples, resolver)
	return func(node string) bool {
		seconds, ok := newest[node]
		if !ok {
			return true
		}
		return sampleFresh(seconds, now, c.staleAfter)
	}
}

// sampleFresh says whether a sample taken at the given Unix time (seconds, as
// timestamp() returns it) is at most staleAfter old. Split before scaling:
// seconds in nanoseconds overflow int64 past the year 2262, and an
// out-of-range float conversion gives a different result on each architecture
// (amd64: the most negative value). A time that is no number, or beyond what
// int64 seconds hold, is stale — never fresh by accident.
func sampleFresh(seconds float64, now time.Time, staleAfter time.Duration) bool {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || math.Abs(seconds) >= math.MaxInt64 {
		return false
	}
	whole, fraction := math.Modf(seconds)
	sampled := time.Unix(int64(whole), int64(fraction*float64(time.Second)))
	return now.Sub(sampled) <= staleAfter
}

type claimKey struct{ namespace, name string }

// pvcUsage joins used and capacity per claim mounted on this cluster's nodes
// (see the package comment for exported_namespace and the k3s duplicate).
func pvcUsage(used, capacity []Sample, resolver *nodeResolver) []PVCUsage {
	usedBy := claimValues(used, resolver)
	capacityBy := claimValues(capacity, resolver)
	claims := make([]PVCUsage, 0, len(usedBy))
	for key, usedBytes := range usedBy {
		capacityBytes, ok := capacityBy[key]
		if !ok || capacityBytes <= 0 {
			continue
		}
		claims = append(claims, PVCUsage{
			Namespace: key.namespace, Name: key.name,
			UsedBytes: toUint(usedBytes), CapacityBytes: toUint(capacityBytes),
		})
	}
	return claims
}

func claimValues(samples []Sample, resolver *nodeResolver) map[claimKey]float64 {
	values := make(map[claimKey]float64, len(samples))
	for _, sample := range samples {
		if _, ours := resolver.resolve(sample.Labels); !ours {
			continue
		}
		namespace := sample.Labels["exported_namespace"]
		if namespace == "" {
			namespace = sample.Labels["namespace"]
		}
		name := sample.Labels["persistentvolumeclaim"]
		if namespace == "" || name == "" {
			continue
		}
		key := claimKey{namespace, name}
		if current, seen := values[key]; !seen || sample.Value > current {
			values[key] = sample.Value
		}
	}
	return values
}

// toUint rounds a non-negative float to uint64 (negative noise → 0).
func toUint(value float64) uint64 {
	if value <= 0 {
		return 0
	}
	return uint64(math.Round(value))
}

// promDuration renders d as a PromQL duration in whole seconds (at least 1s).
func promDuration(d time.Duration) string {
	seconds := int64(d / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return fmt.Sprintf("%ds", seconds)
}

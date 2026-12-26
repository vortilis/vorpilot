// node_groups.go — the cluster's nodes over time, summed by the values of one
// or more node labels (a node pool, a zone, a pool in a zone): allocatable,
// requests and usage of CPU and memory.
//
// A node belongs to a group at each point by the labels the store had for it
// then (kube_node_labels), never by its labels now: pools come and go, nodes
// are replaced and relabelled. So there is no data before the labels reached
// the store (History.LabelsSince), and none at all while it does not have
// them (NodeGroups.Missing): that is said, not guessed around.
//
// The series come per node and are laid out in Go (node_group_members.go):
//   - allocatable and requests carry the node's name (kube-state-metrics);
//   - usage is in the family Cluster Dashboard found, whose series may name a
//     host by address only. An address is used again by another node later, so
//     such a series is resolved at each point (usageNodes). A host that is no
//     node of this cluster, now or in the window, is left out.
//
// Nodes of a cloud also have an estimated cost (node_costs.go).
//
// It is a History of its own target kind: the cache, the one flight per step,
// the bound per cluster and the handling of failures are the history's.
package metricsstore

import (
	"context"
	"math"
	"net"
	"slices"
	"strings"
	"time"
)

// MaxNodeGroupLabels bounds the labels grouped by at once.
const MaxNodeGroupLabels = 3

// maxNodeGroups bounds the groups returned: a label unique to each node would
// make as many charts as nodes. The ones with the most nodes are kept.
const maxNodeGroups = 50

// NodeGroup is the nodes that share the values of the labels grouped by.
type NodeGroup struct {
	// Values, in the order of the labels asked for; "" for a node without the
	// label, or with an empty one.
	Values []string
	// Nodes counts its nodes at the last point the store knows; WithoutUsage
	// the ones of them the store has no usage of in the window (a Windows or a
	// virtual node): they count in allocatable only.
	Nodes, WithoutUsage int
	// Series, with MetricCost among them when a node of the group had a price.
	Series []Series
	// CostIncomplete are the points whose cost lacks a node without a price.
	CostIncomplete []int
	// CostGuessed: some nodes that are gone, of a pool that cannot be told, are
	// priced like the group's nodes of their size.
	CostGuessed bool
	// PastUnpriced counts the nodes gone since that have no price.
	PastUnpriced int
}

// NodeGroupsRequest asks for the cluster's nodes by labels.
type NodeGroupsRequest struct {
	// Labels: 1 to MaxNodeGroupLabels distinct Kubernetes label keys.
	Labels []string
	Window time.Duration
	// Fallback reads the nodes with the caller's own credentials when the
	// cluster's base identity may not; nil for none.
	Fallback NodeLabelReader
}

// NodeGroups is the answer: the history, or why there is none.
type NodeGroups struct {
	History *History
	// Missing: the labels asked for that the store does not have; then the
	// history has no groups. NodeStateMetrics as in NodeLabels.
	Missing          []string
	NodeStateMetrics bool

	// What the nodes the cluster has now cost: nil when none is a cloud's. It is
	// of the last read of the nodes, newer than the history's last point.
	ClusterCost *NodeCost
	// Costs of the history's groups, in their order; nil for a group with no
	// such node now.
	Costs []*NodeCost
	// PricesAsOf is the day ("2026-12-17") of the oldest prices used.
	PricesAsOf string
}

// NodeGroups returns the usage of the cluster's nodes grouped by req.Labels.
// Errors as History's.
func (s *Store) NodeGroups(ctx context.Context, clusterID string, req NodeGroupsRequest) (*NodeGroups, error) {
	src := s.source(ctx, clusterID)
	if src.result.Status != StatusStore {
		return &NodeGroups{History: &History{Status: src.result.Status, Reason: src.result.Reason}}, nil
	}
	labels, err := s.nodeLabelsOf(ctx, clusterID, src, req.Fallback)
	if err != nil {
		return nil, err
	}
	w := newHistoryWindow(req.Window, s.opts.Now(), s.opts.Config)
	empty := &History{Status: StatusStore, Start: w.r.Start, Step: w.r.Step, Points: w.points, TooLarge: labels.TooLarge}
	out := &NodeGroups{History: empty, NodeStateMetrics: labels.NodeStateMetrics}
	if labels.TooLarge {
		return out, nil
	}
	stored := make([]string, len(req.Labels))
	for i, key := range req.Labels {
		label, _ := labels.find(key)
		if stored[i] = label.StoreLabel; stored[i] == "" {
			out.Missing = append(out.Missing, key)
		}
	}
	if len(out.Missing) > 0 {
		return out, nil
	}

	key := historyKey{
		cluster: clusterID, gen: src.gen, kind: TargetNodeGroups, name: strings.Join(stored, ","),
		window: int64(req.Window / time.Second), end: w.r.End.Unix(),
	}
	out.History, err = s.historyFlight(ctx, key, func(ctx context.Context) (*History, error) {
		return s.computeNodeGroups(ctx, clusterID, src, stored, labels, w)
	})
	if err != nil {
		out.History, err = s.historyFailure(ctx, clusterID, src, empty, err)
	}
	if err != nil {
		return nil, err
	}
	out.addCosts(labels.live, stored)
	return out, nil
}

// computeNodeGroups reads the groups by the labels the store has as by.
func (s *Store) computeNodeGroups(ctx context.Context, clusterID string, src historySource, by []string, labels *NodeLabels, w historyWindow) (*History, error) {
	live := labels.live
	var poolLabels []string
	if live.inCloud() {
		poolLabels = labels.poolLabels()
	}
	query, _, release, err := s.opts.Open(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	defer release()
	queries := nodeGroupQueries(src.result.CPUMemoryFamily, by, poolLabels, w)
	if live.inCloud() {
		queries = append(queries, capacityQuery)
	}
	answers := runQueries(ctx, query, src.endpoint, w, queries)
	if answers.failedMain != nil {
		return nil, answers.failedMain
	}
	history := &History{
		Status: StatusStore, Start: w.r.Start, Step: w.r.Step, Points: w.points, Partial: answers.failedAux != nil,
	}
	members := newGroupMembers(answers.nodeLabels, by, live, w)
	members.addRecent(answers.recentLabels)
	switch {
	case members.since >= w.points:
		history.LabelsPending = true
		return history, nil
	case members.since > 0:
		history.LabelsSince = w.r.Start.Add(time.Duration(members.since) * w.r.Step)
	}
	if len(answers.requests) > 0 {
		history.RequestsSource = RequestsHistory
	}
	history.Groups, history.GroupsTotal = members.sum(nodeGroupValues(answers, members, src.nodes, w), maxNodeGroups)
	if live.inCloud() {
		newCostHistory(answers, members, live, poolLabels).addTo(history.Groups, members)
	}
	return history, nil
}

// capacityQuery is the size of the machines: what a node that is gone was.
var capacityQuery = historyQuery{
	expr: `max by (node, exported_node, resource) (kube_node_status_capacity{resource=~"cpu|memory|` + nvidiaGPULabel + `"})`,
	into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.capacity = s },
}

// nodeGroupQueries are the per-node series; labels are the store's names of
// the labels grouped by, poolLabels of the ones that name a node's pool.
func nodeGroupQueries(family Family, labels, poolLabels []string, w historyWindow) []historyQuery {
	by := slices.Clone(labels)
	for _, label := range poolLabels {
		if !slices.Contains(by, label) {
			by = append(by, label)
		}
	}
	byLabels := `max by (node, exported_node, ` + strings.Join(by, ", ") + `) `
	var usage []historyQuery
	if family == FamilyCAdvisor {
		usage = []historyQuery{
			{expr: `max by (node, instance) (` + w.average(`container_cpu_usage_seconds_total{id="/"}`) + `)`,
				main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.cpu = s }},
			{expr: `max by (node, instance) (max_over_time(container_memory_working_set_bytes{id="/"}[` + w.peakWindow + `]))`,
				main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.memory = s }},
		}
	} else {
		usage = nodeExporterQueries(w)
	}
	return append(usage,
		historyQuery{expr: unameInfo, main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.uname = s }},
		historyQuery{expr: byLabels + `(kube_node_labels)`,
			main: true, into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.nodeLabels = s }},
		historyQuery{expr: byLabels + `(last_over_time(kube_node_labels[` + w.rateWindow + `]))`,
			into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.recentLabels = s }},
		historyQuery{expr: `max by (node, exported_node, internal_ip) (kube_node_info)`,
			into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.nodeInfo = s }},
		historyQuery{expr: `max by (node, exported_node, resource) (kube_node_status_allocatable{resource=~"cpu|memory"})`,
			into: func(a *historyAnswers, s []RangeSeries, _ []Sample) { a.allocatable = s }},
		requestsQuery("node, exported_node, resource"))
}

// nodeValues are one metric's values per node, on the window's points.
type nodeValues map[string][]float64

// add keeps the largest value of a node's point: a node scraped twice counts
// once.
func (v nodeValues) add(node string, i int, value float64, w historyWindow) {
	values := v[node]
	if values == nil {
		values = w.empty()
		v[node] = values
	}
	if math.IsNaN(values[i]) || value > values[i] {
		values[i] = value
	}
}

// nodeGroupValues lays the answers out per metric and node.
func nodeGroupValues(answers *historyAnswers, members *groupMembers, index *nodeIndex, w historyWindow) map[Metric]nodeValues {
	hosts := newUsageNodes(answers.uname, answers.nodeInfo, members.has, index, w)
	cpuAllocatable, memoryAllocatable := byResource(answers.allocatable)
	cpuRequests, memoryRequests := byResource(answers.requests)
	return map[Metric]nodeValues{
		MetricCPU:               layOut(answers.cpu, w, hosts.of),
		MetricMemory:            layOut(answers.memory, w, hosts.of),
		MetricCPUAllocatable:    byNodeName(cpuAllocatable, w),
		MetricMemoryAllocatable: byNodeName(memoryAllocatable, w),
		MetricCPURequests:       byNodeName(cpuRequests, w),
		MetricMemoryRequests:    byNodeName(memoryRequests, w),
	}
}

// byNodeName lays out kube-state-metrics' series, which name their node.
func byNodeName(series []RangeSeries, w historyWindow) nodeValues {
	// A pod on no node yet has no exported_node: under honor_labels false its
	// requests would pass for the node kube-state-metrics runs on.
	renamed := slices.ContainsFunc(series, func(s RangeSeries) bool { return s.Labels["exported_node"] != "" })
	return layOut(series, w, func(labels map[string]string) func(int) string {
		if renamed && labels["exported_node"] == "" {
			return func(int) string { return "" }
		}
		node := kubeStateNode(labels)
		return func(int) string { return node }
	})
}

// layOut puts series on the points of the nodes they are about: nodeAt gives,
// for a series' labels, its node at each point ("" for none).
func layOut(series []RangeSeries, w historyWindow, nodeAt func(map[string]string) func(int) string) nodeValues {
	out := make(nodeValues)
	for _, s := range series {
		at := nodeAt(s.Labels)
		for _, p := range s.Points {
			if i, ok := w.index(p.T); ok {
				if node := at(i); node != "" {
					out.add(node, i, p.V, w)
				}
			}
		}
	}
	return out
}

// usageNodes names the node behind a usage series at each point: its `node`
// label, else the node that had the series' address then (kube_node_info), else
// the chain of nodeResolver over the nodes of the whole window.
type usageNodes struct {
	w     historyWindow
	had   func(node string) bool // a node of the cluster at some time in the window
	index *nodeIndex             // nil when the nodes are unknown
	// addresses: per internal address, the node that had it at each point.
	addresses map[string][]string
	// hostnames: per scraped instance, the hostname node_uname_info had for it
	// at each point ("" for none).
	hostnames map[string][]string
}

func newUsageNodes(uname, info []RangeSeries, had func(string) bool, index *nodeIndex, w historyWindow) *usageNodes {
	return &usageNodes{
		w: w, had: had, index: index,
		addresses: byPoint(info, w, func(labels map[string]string) (string, string) {
			return labels["internal_ip"], kubeStateNode(labels)
		}),
		hostnames: byPoint(uname, w, func(labels map[string]string) (string, string) {
			return labels["instance"], labels["nodename"]
		}),
	}
}

// byPoint lays info series out as a value at each point per key; pair takes
// both from a series' labels, and a series without either is left out.
func byPoint(series []RangeSeries, w historyWindow, pair func(map[string]string) (key, value string)) map[string][]string {
	out := make(map[string][]string)
	for _, s := range series {
		key, value := pair(s.Labels)
		if key == "" || value == "" {
			continue
		}
		at := out[key]
		if at == nil {
			at = make([]string, w.points)
			out[key] = at
		}
		for _, p := range s.Points {
			if i, ok := w.index(p.T); ok {
				at[i] = value
			}
		}
	}
	return out
}

// known keeps a name that is a node of this cluster, now or in the window.
func (n *usageNodes) known(name string) string {
	if n.had(name) || (n.index != nil && n.index.names[name]) {
		return name
	}
	return ""
}

// address is the current node at an address, "" when none is known.
func (n *usageNodes) address(address string) string {
	if n.index == nil {
		return ""
	}
	return n.index.byAddress[address]
}

// of gives a series' node at each point.
func (n *usageNodes) of(labels map[string]string) func(int) string {
	if node := labels["node"]; node != "" {
		name := n.known(node)
		return func(int) string { return name }
	}
	instance := labels["instance"]
	host, _, err := net.SplitHostPort(instance)
	if err != nil {
		host = instance
	}
	byHostname, addresses := n.byHostname(instance, host), n.addresses[host]
	at := func(i int) string {
		if addresses != nil && addresses[i] != "" {
			return addresses[i]
		}
		return byHostname(i) // kube-state-metrics away, or another address family
	}
	return func(i int) string {
		// A host that left still has a value while its samples are in the rate
		// window: it is the node it was then.
		for back := range min(n.w.ratePoints, i) + 1 {
			if node := at(i - back); node != "" {
				return node
			}
		}
		return ""
	}
}

// byHostname gives the node of an instance scraped at host by the hostname it
// reported at each point.
func (n *usageNodes) byHostname(instance, host string) func(int) string {
	current := n.address(host)
	if current == "" {
		current = n.known(host) // a name: kubelet / cAdvisor of the plain charts
	}
	hostnames, latest := n.hostnames[instance], ""
	for _, hostname := range hostnames {
		if hostname != "" {
			latest = hostname
		}
	}
	if latest == "" {
		return func(int) string { return current }
	}
	return func(i int) string {
		hostname := hostnames[i]
		if name := n.known(hostname); name != "" {
			return name
		}
		// A node registered under its FQDN has the short hostname here.
		if name := n.address(hostname); name != "" {
			return name
		}
		if hostname == latest {
			return current
		}
		return "" // an earlier host at an address that is another node's now
	}
}

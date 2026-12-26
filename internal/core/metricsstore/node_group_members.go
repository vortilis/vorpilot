// node_group_members.go — which group each node was in at each point of a
// window, by its labels in the store, and the sums over the groups.
package metricsstore

import (
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// groupMembers says which group each node was in at each point.
type groupMembers struct {
	w      historyWindow
	labels []string   // the store's names of the labels grouped by
	groups [][]string // the values of each group, sorted
	// at: the node's group at each point, an index into groups; -1 when it was
	// in none — it was not there, or its labels were not in the store.
	at map[string][]int
	// recent: as at, and the group of a node that was there within the rate
	// window before the point. CPU is an average over that window, so a node
	// that left has its share of it for a while; its memory and allocatable
	// are gone with it.
	recent map[string][]int
	// known: at each point, whether the store has the labels of any node;
	// false while kube-state-metrics is away.
	known []bool
	// since is the first point the store can group by every label; w.points
	// when it has one of them at no point.
	since int
}

// liveNodes are the cluster's nodes at the last read of their labels.
type liveNodes struct {
	nodes map[string]liveNode // by name
	// labelled: per label of the store, its value on each node, by the node's
	// index; "" on a node without it.
	labelled map[string][]string
	// pricesAsOf is the day of the prices the nodes are priced at; "" for none.
	pricesAsOf string
}

func (l *liveNodes) has(node string) bool {
	if l == nil {
		return false
	}
	_, found := l.nodes[node]
	return found
}

// value is a label of the store on a live node; "" without it.
func (l *liveNodes) value(label string, node liveNode) string {
	if values := l.labelled[label]; values != nil {
		return values[node.index]
	}
	return ""
}

const (
	// valuesSeparator is in no label value.
	valuesSeparator = "\x00"
	// lateLabels: a node the cluster still has keeps its group over this many
	// last points without its labels: a scrape is late, or one shard of
	// kube-state-metrics is away.
	lateLabels = 2
	// lateLabelling: a node may get a label this long after joining (a device
	// plugin that looks for a GPU first) and still pass for one that came with
	// it.
	lateLabelling = 15 * time.Minute
)

// newGroupMembers lays kube_node_labels out. labels are the store's names of
// the labels grouped by; live is nil when the nodes are unknown.
func newGroupMembers(series []RangeSeries, labels []string, live *liveNodes, w historyWindow) *groupMembers {
	m := &groupMembers{w: w, labels: labels, at: make(map[string][]int), known: make([]bool, w.points)}
	byValues := m.byValues(series)
	for group, key := range slices.Sorted(maps.Keys(byValues)) {
		m.groups = append(m.groups, strings.Split(key, valuesSeparator))
		m.place(m.at, byValues[key], group)
	}
	for _, at := range m.at {
		for i, group := range at {
			m.known[i] = m.known[i] || group >= 0
		}
	}
	m.since = slices.Index(m.known, true)
	if m.since < 0 {
		m.since = w.points
	}
	for label := range labels {
		m.since = max(m.since, m.labelSince(label, live))
	}
	for node, at := range m.at {
		m.carry(at, live.has(node))
	}
	return m
}

// byValues collects the series by the values of the labels grouped by. Placed
// in the order of the keys, a node with two sets of values at one point
// (relabelled a moment ago, the older series not stale yet) always gets the
// same: the last, which never is the one without values.
func (m *groupMembers) byValues(series []RangeSeries) map[string][]RangeSeries {
	out := make(map[string][]RangeSeries)
	for _, s := range series {
		values := make([]string, len(m.labels))
		for i, label := range m.labels {
			values[i] = s.Labels[label]
		}
		key := strings.Join(values, valuesSeparator)
		out[key] = append(out[key], s)
	}
	return out
}

// place puts the nodes of series in group.
func (m *groupMembers) place(nodes map[string][]int, series []RangeSeries, group int) {
	for _, s := range series {
		node := kubeStateNode(s.Labels)
		if node == "" {
			continue
		}
		at := nodes[node]
		if at == nil {
			at = make([]int, m.w.points)
			for i := range at {
				at[i] = -1
			}
			nodes[node] = at
		}
		for _, p := range s.Points {
			if i, ok := m.w.index(p.T); ok {
				at[i] = group
			}
		}
	}
}

// addRecent lays out the labels each node had within the rate window before
// each point. A node that came and left between two points is known only here.
// Groups no node is in at any point stay out: they have CPU and nothing else.
func (m *groupMembers) addRecent(series []RangeSeries) {
	m.recent = make(map[string][]int, len(m.at))
	byValues := m.byValues(series)
	for group, values := range m.groups {
		m.place(m.recent, byValues[strings.Join(values, valuesSeparator)], group)
	}
	for _, recent := range m.recent {
		for i := range min(m.since, len(recent)) {
			recent[i] = -1
		}
	}
	for node, at := range m.at {
		recent := m.recent[node]
		if recent == nil {
			m.recent[node] = at
			continue
		}
		for i, group := range at {
			if group >= 0 {
				recent[i] = group
			}
		}
	}
}

// has: a node of this cluster in the window.
func (m *groupMembers) has(node string) bool {
	return m.at[node] != nil || m.recent[node] != nil
}

// labelSince is the point the store has a label from. A label that first shows
// on a node the store knew before without it was only then exported; one that
// comes with a new node was not on any node before, and the earlier ones are
// nodes without it: 0. A label exported while no node carries it looks the
// same as the second: the store holds nothing that tells them apart.
func (m *groupMembers) labelSince(label int, live *liveNodes) int {
	first := m.w.points
	for _, at := range m.at {
		for i, group := range at[:first] {
			if group >= 0 && m.groups[group][label] != "" {
				first = i
				break
			}
		}
	}
	if first == m.w.points {
		// At no point, though the store has it by now: with a node that joined
		// after the last point, or just exported.
		if m.cameWithNewNodes(live, m.labels[label]) {
			return 0
		}
		return first
	}
	start := slices.Index(m.known, true)
	settling := max(1, int(lateLabelling/m.w.r.Step))
	for _, at := range m.at {
		if group := at[first]; group < 0 || m.groups[group][label] == "" {
			continue
		}
		joined := slices.IndexFunc(at, func(g int) bool { return g >= 0 })
		if joined < first && (joined == start || first-joined > settling) {
			return first
		}
	}
	return 0
}

// cameWithNewNodes: every node that has label joined after the last point.
func (m *groupMembers) cameWithNewNodes(live *liveNodes, label string) bool {
	if live == nil {
		return false
	}
	some := false
	for name, node := range live.nodes {
		if live.value(label, node) == "" {
			continue
		}
		if m.at[name] != nil {
			return false
		}
		some = true
	}
	return some
}

// carry keeps a node in its group over the points without its labels while it
// was there all the same: between two points with them, and while
// kube-state-metrics was away altogether. A node missing while the others are
// there is gone — its last memory peak must not be added to its replacement's —
// unless the cluster still has it (current) and its labels are only late.
// Before the labels are in the store nobody is in a group.
func (m *groupMembers) carry(at []int, current bool) {
	last := -1 // the last point with the node's labels
	for i, group := range at {
		if group >= 0 {
			last = i
		}
	}
	group := -1
	for i := range at {
		switch {
		case i < m.since:
			at[i] = -1
		case at[i] >= 0:
			group = at[i]
		case i < last || !m.known[i] || (current && i <= last+lateLabels):
			at[i] = group
		default:
			group = -1 // gone, whatever comes after
		}
	}
}

// lastKnown is the last point the store has labels for; -1 for none.
func (m *groupMembers) lastKnown() int {
	last := m.w.points - 1
	for last >= 0 && !m.known[last] {
		last--
	}
	return last
}

// nodesNow lists the nodes of each group at the last point the store has labels
// for.
func (m *groupMembers) nodesNow() [][]string {
	nodes := make([][]string, len(m.groups))
	last := m.lastKnown()
	if last < m.since {
		return nodes
	}
	for node, at := range m.at {
		if group := at[last]; group >= 0 {
			nodes[group] = append(nodes[group], node)
		}
	}
	return nodes
}

// sum adds up the nodes' values by group. It returns the limit groups with the
// most nodes now, of the total that had a node since the labels are there. A
// point is a gap when no node of the group has a value there.
func (m *groupMembers) sum(metrics map[Metric]nodeValues, limit int) (out []NodeGroup, total int) {
	nodes := m.nodesNow()
	order := m.present()
	total = len(order)
	slices.SortStableFunc(order, func(a, b int) int { return len(nodes[b]) - len(nodes[a]) })
	order = order[:min(total, limit)]
	sums := m.sums(metrics, order)
	for _, group := range order {
		result := NodeGroup{Values: m.groups[group], Nodes: len(nodes[group])}
		for _, node := range nodes[group] {
			if metrics[MetricCPU][node] == nil && metrics[MetricMemory][node] == nil {
				result.WithoutUsage++
			}
		}
		for _, metric := range slices.Sorted(maps.Keys(sums[group])) {
			result.Series = append(result.Series, Series{Metric: metric, Values: sums[group][metric]})
		}
		out = append(out, result)
	}
	return out, total
}

// sums adds up the nodes' values over the chosen groups only: a group past the
// limit costs nothing.
func (m *groupMembers) sums(metrics map[Metric]nodeValues, chosen []int) map[int]map[Metric][]float64 {
	sums := make(map[int]map[Metric][]float64, len(chosen))
	for _, group := range chosen {
		sums[group] = make(map[Metric][]float64)
	}
	for metric, byNode := range metrics {
		groupsOf := m.at
		if metric == MetricCPU && m.recent != nil {
			groupsOf = m.recent
		}
		for node, values := range byNode {
			for i, group := range groupsOf[node] {
				if sum := sums[group]; sum != nil && !math.IsNaN(values[i]) {
					m.addTo(sum, metric, i, values[i])
				}
			}
		}
	}
	return sums
}

// present lists the groups that have a node at some point, in order.
func (m *groupMembers) present() []int {
	present := make(map[int]bool)
	for _, at := range m.at {
		for _, group := range at {
			if group >= 0 {
				present[group] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(present))
}

func (m *groupMembers) addTo(sums map[Metric][]float64, metric Metric, i int, value float64) {
	sum := sums[metric]
	if sum == nil {
		sum = m.w.empty()
		sums[metric] = sum
	}
	if math.IsNaN(sum[i]) {
		sum[i] = value
	} else {
		sum[i] += value
	}
}

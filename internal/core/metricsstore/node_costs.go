// node_costs.go — what the nodes of a group are estimated to cost, now and over
// the window, at today's public prices (nodeprice).
//
// Now: the nodes the cluster has, priced by their own labels.
//
// Over the window: at each point, the nodes the group had then. The store does
// not say what a node that is gone was: its machine type is in no metric unless
// kube-state-metrics is told to export it. But nodes of one pool are alike, so a
// gone node costs what the pool's live nodes of its size cost (similar):
//   - its pool is in the labels the store has, else in its name (GKE, AKS); a
//     pool with no such node left gives no price;
//   - with no pool to be told, its group's live nodes stand in for it, and the
//     group says so (NodeGroup.CostGuessed);
//   - live nodes that match and differ in price (spot and on-demand in one
//     Karpenter pool) give their average.
//
// The size is the machine's capacity, not allocatable: that depends on the
// kubelet's settings. A point where some nodes have no price is marked
// (NodeGroup.CostIncomplete): a sum without them would pass for a saving.
package metricsstore

import (
	"math"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"vortilis.com/vorpilot/internal/core/nodeprice"
)

// nvidiaGPU is the resource of a node's NVIDIA GPUs; the store has it under the
// name kube-state-metrics gives it.
const (
	nvidiaGPU      = corev1.ResourceName("nvidia.com/gpu")
	nvidiaGPULabel = "nvidia_com_gpu"
)

// memoryTolerance: machines of one type report a little more or less memory.
const memoryTolerance = 0.03

// nodeSize is the capacity of a machine; a zero cpu is a size not known.
type nodeSize struct{ cpu, memory, gpus float64 }

func (s nodeSize) like(o nodeSize) bool {
	return s.cpu > 0 && math.Abs(s.cpu-o.cpu) < 0.01 && s.gpus == o.gpus &&
		math.Abs(s.memory-o.memory) <= memoryTolerance*max(s.memory, o.memory)
}

// NodeFacts are what grouping and pricing need of a node.
type NodeFacts struct {
	Labels     map[string]string
	ProviderID string
	size       nodeSize
}

func newNodeFacts(node *corev1.Node) NodeFacts {
	quantity := func(name corev1.ResourceName) float64 {
		amount := node.Status.Capacity[name]
		return amount.AsApproximateFloat64()
	}
	return NodeFacts{
		Labels: node.Labels, ProviderID: node.Spec.ProviderID,
		size: nodeSize{cpu: quantity(corev1.ResourceCPU), memory: quantity(corev1.ResourceMemory), gpus: quantity(nvidiaGPU)},
	}
}

// liveNode is a node the cluster has: its price and what makes others like it.
type liveNode struct {
	index int // into liveNodes.labelled
	price nodeprice.Price
	size  nodeSize
	pool  string // its pool label and the value; "" without one
	named string // the pool in its name
}

func newLiveNode(book *nodeprice.Book, name string, facts NodeFacts) liveNode {
	price, err := book.Price(nodeprice.Node{
		Name: name, ProviderID: facts.ProviderID, Labels: facts.Labels, GPUs: int64(facts.size.gpus),
	})
	if err != nil {
		// The table is built in and its tests read all of it: not to be seen,
		// and no reason to leave the usage out.
		price = nodeprice.Price{Gap: nodeprice.GapUnknownType}
	}
	return liveNode{price: price, size: facts.size, pool: nodeprice.PoolOf(facts.Labels), named: nodeprice.PoolInName(name)}
}

// NodeCost is what nodes cost now.
type NodeCost struct {
	// PerHour in USD, of the nodes with a price; Priced counts them.
	PerHour float64
	Priced  int
	// Spot counts the spot nodes.
	Spot int
	// Unpriced counts the nodes without a price by the reason. Nodes of no
	// cloud are not among them.
	Unpriced map[nodeprice.Gap]int
}

// costOf sums nodes up; nil when none of them is a cloud's.
func costOf(nodes []liveNode) *NodeCost {
	cost := &NodeCost{Unpriced: make(map[nodeprice.Gap]int)}
	cloud := false
	for _, node := range nodes {
		if node.price.Gap == nodeprice.GapNotCloud {
			continue
		}
		cloud = true
		if node.price.Spot {
			cost.Spot++
		}
		if node.price.Gap != nodeprice.GapNone {
			cost.Unpriced[node.price.Gap]++
			continue
		}
		cost.PerHour += node.price.PerHour
		cost.Priced++
	}
	if !cloud {
		return nil
	}
	return cost
}

// inCloud: some node is a cloud's, so there is a cost to speak of.
func (l *liveNodes) inCloud() bool {
	return l != nil && slices.ContainsFunc(l.list(), func(node liveNode) bool { return node.price.Gap != nodeprice.GapNotCloud })
}

func (l *liveNodes) list() []liveNode {
	out := make([]liveNode, 0, len(l.nodes))
	for _, node := range l.nodes {
		out = append(out, node)
	}
	return out
}

// byGroup collects the live nodes by the values of labels (the store's names),
// keyed as groupMembers.byValues does.
func (l *liveNodes) byGroup(labels []string) map[string][]liveNode {
	out := make(map[string][]liveNode)
	for _, node := range l.nodes {
		values := make([]string, len(labels))
		for i, label := range labels {
			values[i] = l.value(label, node)
		}
		key := strings.Join(values, valuesSeparator)
		out[key] = append(out[key], node)
	}
	return out
}

// addCosts fills what the groups and the cluster cost now. labels are the
// store's names of the labels grouped by.
func (g *NodeGroups) addCosts(live *liveNodes, labels []string) {
	if !live.inCloud() {
		return
	}
	g.ClusterCost, g.PricesAsOf = costOf(live.list()), live.pricesAsOf
	byGroup := live.byGroup(labels)
	for _, group := range g.History.Groups {
		g.Costs = append(g.Costs, costOf(byGroup[strings.Join(group.Values, valuesSeparator)]))
	}
}

// poolLabels are the store's names of the labels that name a pool, the most
// telling first. A label no live node has cannot be found by its values: a pool
// scaled to nothing may have been the only one with it, so it is asked for by
// kube-state-metrics' name.
func (l *NodeLabels) poolLabels() []string {
	out := make([]string, 0, len(nodeprice.PoolLabels))
	for _, key := range nodeprice.PoolLabels {
		if label, found := l.find(key); found && label.StoreLabel != "" {
			out = append(out, label.StoreLabel)
		} else {
			out = append(out, kubeStateLabel(key))
		}
	}
	return out
}

// storedPool is a node's pool by a label of the store. The label counts: a node
// group and a Karpenter pool may share a name.
type storedPool struct{ label, value string }

// costHistory prices the nodes of a window.
type costHistory struct {
	live *liveNodes
	// groupLive: the live nodes of each group by its values.
	groupLive map[string][]liveNode
	// pools: the pool each node had by the store's labels.
	pools map[string]storedPool
	// alike: the price of a size among the nodes a gone one is compared with.
	alike map[likeness]nodeprice.Price
	// sizes per node at each point; gpus is the most a node had: they show only
	// once the driver is there.
	cpu, memory nodeValues
	gpus        map[string]float64
}

func newCostHistory(answers *historyAnswers, m *groupMembers, live *liveNodes, poolLabels []string) *costHistory {
	h := &costHistory{
		live: live, groupLive: live.byGroup(m.labels), pools: make(map[string]storedPool),
		alike: make(map[likeness]nodeprice.Price), gpus: make(map[string]float64),
	}
	for _, series := range answers.nodeLabels {
		for _, label := range poolLabels {
			if pool := series.Labels[label]; pool != "" {
				h.pools[kubeStateNode(series.Labels)] = storedPool{label, pool}
				break
			}
		}
	}
	cpu, memory := byResource(answers.capacity)
	h.cpu, h.memory = byNodeName(cpu, m.w), byNodeName(memory, m.w)
	var gpus []RangeSeries
	for _, series := range answers.capacity {
		if series.Labels["resource"] == nvidiaGPULabel {
			gpus = append(gpus, series)
		}
	}
	for node, values := range byNodeName(gpus, m.w) {
		for _, value := range values {
			if value > h.gpus[node] {
				h.gpus[node] = value
			}
		}
	}
	return h
}

// sizeAt is a node's size at a point, or at the nearest one before it, else
// after it, that has one: kube-state-metrics may have been away.
func (h *costHistory) sizeAt(node string, i int) nodeSize {
	cpu, memory := h.cpu[node], h.memory[node]
	if cpu == nil || memory == nil {
		return nodeSize{}
	}
	at := func(i int) (nodeSize, bool) {
		return nodeSize{cpu: cpu[i], memory: memory[i], gpus: h.gpus[node]}, !math.IsNaN(cpu[i]) && !math.IsNaN(memory[i])
	}
	for back := i; back >= 0; back-- {
		if size, known := at(back); known {
			return size
		}
	}
	for next := i + 1; next < len(cpu); next++ {
		if size, known := at(next); known {
			return size
		}
	}
	return nodeSize{}
}

// price is what a node of size in the group of values cost; guessed when the
// group's nodes had to stand in for its pool's.
func (h *costHistory) price(node string, size nodeSize, values string) (price nodeprice.Price, guessed bool) {
	// By name alone: whatever it was, its cloud billed the pods.
	if nodeprice.IsAutopilot(node) {
		return nodeprice.Price{Gap: nodeprice.GapBilledByPod}, false
	}
	if live, isLive := h.live.nodes[node]; isLive {
		// A machine may have had another size under the same name; GPUs only
		// show late.
		then := nodeSize{cpu: size.cpu, memory: size.memory, gpus: live.size.gpus}
		if size.cpu == 0 || then.like(live.size) {
			return live.price, false
		}
	}
	like := likeness{size: size}
	if pool, found := h.pools[node]; found {
		like.pool = pool
	} else if named := nodeprice.PoolInName(node); named != "" && h.live.onePool(named) {
		like.named = named
	} else {
		like.group, guessed = values, true
	}
	price, known := h.alike[like]
	if !known {
		price = similar(h.candidates(like), size)
		h.alike[like] = price
	}
	return price, guessed
}

// likeness is what a node that is gone is compared by: its size among the nodes
// of its pool, by a label or by its name, else of its group.
type likeness struct {
	pool  storedPool
	named string
	group string
	size  nodeSize
}

func (h *costHistory) candidates(like likeness) []liveNode {
	var out []liveNode
	switch {
	case like.pool.label != "":
		for _, node := range h.live.nodes {
			if h.live.value(like.pool.label, node) == like.pool.value {
				out = append(out, node)
			}
		}
	case like.named != "":
		for _, node := range h.live.nodes {
			if node.named == like.named {
				out = append(out, node)
			}
		}
	default:
		return h.groupLive[like.group]
	}
	return out
}

// onePool: the live nodes with this pool in their names are of one pool. A long
// name is cut short, and then pools may share what is left of it.
func (l *liveNodes) onePool(named string) bool {
	pool, some := "", false
	for _, node := range l.nodes {
		if node.named != named {
			continue
		}
		if some && node.pool != pool {
			return false
		}
		pool, some = node.pool, true
	}
	return true
}

// similar is the average price of the nodes of a size: none when there is no
// such node, or when one of them has none itself. Own hardware among a cloud's
// nodes says nothing of them.
func similar(nodes []liveNode, size nodeSize) nodeprice.Price {
	sum, count, own := 0.0, 0, 0
	for _, node := range nodes {
		switch {
		case !size.like(node.size):
		case node.price.Gap == nodeprice.GapNotCloud:
			own++
		case node.price.Gap != nodeprice.GapNone:
			return nodeprice.Price{Gap: nodeprice.GapUnknownType}
		default:
			sum += node.price.PerHour
			count++
		}
	}
	switch {
	case count > 0:
		return nodeprice.Price{PerHour: sum / float64(count)}
	case own > 0:
		return nodeprice.Price{Gap: nodeprice.GapNotCloud}
	}
	return nodeprice.Price{Gap: nodeprice.GapUnknownType}
}

// addTo gives the groups their cost over the window.
func (h *costHistory) addTo(groups []NodeGroup, m *groupMembers) {
	byValues := make(map[string]*groupCost, len(groups))
	for _, group := range groups {
		values := strings.Join(group.Values, valuesSeparator)
		byValues[values] = newGroupCost(m.w, values)
	}
	chosen := make(map[int]*groupCost, len(groups)) // by the index into m.groups
	for index, values := range m.groups {
		if cost := byValues[strings.Join(values, valuesSeparator)]; cost != nil {
			chosen[index] = cost
		}
	}
	last := m.lastKnown()
	for node, at := range m.at {
		_, stays := h.live.nodes[node]
		// There at the last point but not in the list read before it: new.
		stays = stays || (last >= 0 && at[last] >= 0)
		h.addNode(chosen, node, at, stays)
	}
	for i := range groups {
		byValues[strings.Join(groups[i].Values, valuesSeparator)].finish(&groups[i], m)
	}
}

func (h *costHistory) addNode(chosen map[int]*groupCost, node string, at []int, stays bool) {
	type pricedAs struct {
		group int
		size  nodeSize
	}
	was := pricedAs{group: -1}
	var price nodeprice.Price
	var guessed bool
	for i, group := range at {
		cost := chosen[group]
		if cost == nil {
			continue
		}
		if now := (pricedAs{group, h.sizeAt(node, i)}); now != was {
			was = now
			price, guessed = h.price(node, now.size, cost.values)
		}
		cost.add(i, price, guessed, node, stays)
	}
}

// groupCost adds one group's nodes up.
type groupCost struct {
	values   string
	sum      []float64
	priced   []bool
	unpriced []bool
	guessed  bool
	gone     map[string]bool // the nodes gone without a price
}

func newGroupCost(w historyWindow, values string) *groupCost {
	return &groupCost{
		values: values, sum: make([]float64, w.points), priced: make([]bool, w.points), unpriced: make([]bool, w.points),
		gone: make(map[string]bool),
	}
}

func (c *groupCost) add(i int, price nodeprice.Price, guessed bool, node string, stays bool) {
	switch price.Gap {
	case nodeprice.GapNotCloud:
	case nodeprice.GapNone:
		c.sum[i] += price.PerHour
		c.priced[i] = true
		c.guessed = c.guessed || guessed
	default:
		c.unpriced[i] = true
		if !stays && price.Gap != nodeprice.GapBilledByPod {
			c.gone[node] = true
		}
	}
}

// finish writes the cost into the group: a point with no node of a cloud costs
// nothing, one with none but unpriced nodes is a gap.
func (c *groupCost) finish(group *NodeGroup, m *groupMembers) {
	group.PastUnpriced = len(c.gone)
	if !slices.Contains(c.priced, true) {
		return
	}
	group.CostGuessed = c.guessed
	for i := range c.sum {
		switch {
		case i < m.since, c.unpriced[i] && !c.priced[i]:
			c.sum[i] = math.NaN()
		case c.unpriced[i]:
			group.CostIncomplete = append(group.CostIncomplete, i)
		}
	}
	group.Series = append(group.Series, Series{Metric: MetricCost, Values: c.sum})
}

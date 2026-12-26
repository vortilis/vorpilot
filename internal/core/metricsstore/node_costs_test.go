// node_costs_test.go — the cost of the nodes of a group: now, and at each point
// of a window with nodes that are gone since.
package metricsstore

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"vortilis.com/vorpilot/internal/core/nodeprice"
)

const gib = 1 << 30

var (
	small = nodeSize{cpu: 4, memory: 16 * gib}
	large = nodeSize{cpu: 8, memory: 32 * gib}
)

// at is a live node with a price per hour.
func at(perHour float64, size nodeSize, pool string) liveNode {
	return liveNode{price: nodeprice.Price{PerHour: perHour}, size: size, pool: pool}
}

func without(gap nodeprice.Gap, size nodeSize, pool string) liveNode {
	return liveNode{price: nodeprice.Price{Gap: gap}, size: size, pool: pool}
}

// costCase is a window's nodes: their labels and sizes in the store, and the
// ones the cluster has now, each of a pool by the label "pool" or by another
// one ("karpenter=default").
type costCase struct {
	by     []string // grouped by; default pool
	pools  []string // the store's labels that name a pool; default pool
	labels []RangeSeries
	sizes  []RangeSeries
	live   map[string]liveNode
}

// sized is a node's capacity at the points from..to.
func sized(from, to int, node string, size nodeSize) []RangeSeries {
	out := []RangeSeries{
		onPoints(from, to, size.cpu, "node", node, "resource", "cpu"),
		onPoints(from, to, size.memory, "node", node, "resource", "memory"),
	}
	if size.gpus > 0 {
		out = append(out, onPoints(to, to, size.gpus, "node", node, "resource", nvidiaGPULabel)) // the driver comes late
	}
	return out
}

func (c costCase) groups(t *testing.T) []NodeGroup {
	t.Helper()
	by := c.by
	if by == nil {
		by = []string{"pool"}
	}
	pools := c.pools
	if pools == nil {
		pools = []string{"pool"}
	}
	live := liveOf(c.live)
	for name, node := range c.live {
		label, value, found := strings.Cut(node.pool, "=")
		if !found {
			label, value = "pool", node.pool
		}
		live.label(name, label, value)
	}
	for _, series := range c.labels {
		node := kubeStateNode(series.Labels)
		if !live.has(node) {
			continue
		}
		for label, value := range series.Labels {
			live.label(node, label, value)
		}
	}
	members := newGroupMembers(c.labels, by, live, groupWindow())
	groups, _ := members.sum(nil, maxNodeGroups)
	newCostHistory(&historyAnswers{nodeLabels: c.labels, capacity: c.sizes}, members, live, pools).addTo(groups, members)
	return groups
}

func groupOf(t *testing.T, groups []NodeGroup, values ...string) NodeGroup {
	t.Helper()
	for _, group := range groups {
		if strings.Join(group.Values, "/") == strings.Join(values, "/") {
			return group
		}
	}
	t.Fatalf("no group %v in %+v", values, groups)
	return NodeGroup{}
}

func costRow(t *testing.T, groups []NodeGroup, values ...string) string {
	t.Helper()
	return row(groupSeries(t, groups, MetricCost, values...))
}

func TestCost_GoneNodesCostWhatTheirPoolsNodesDo(t *testing.T) {
	groups := costCase{
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "a", "pool", "blue"),
			onPoints(0, 4, 1, "node", "gone", "pool", "blue"),
			onPoints(0, 2, 1, "node", "gone-large", "pool", "blue"),
			onPoints(0, 9, 1, "node", "b", "pool", "green"),
		},
		sizes: slicesOf(
			sized(0, 9, "a", small), sized(0, 9, "b", small), sized(0, 9, "big", large),
			// A little less memory than a's: the same machine.
			sized(0, 4, "gone", nodeSize{cpu: 4, memory: 15.8 * gib}), sized(0, 2, "gone-large", large)),
		live: map[string]liveNode{"a": at(1, small, "blue"), "big": at(3, large, "blue"), "b": at(2, small, "green")},
	}.groups(t)
	if got := costRow(t, groups, "blue"); got != "5552211111" {
		t.Errorf("blue: %s", got)
	}
	if got := costRow(t, groups, "green"); got != "2222222222" {
		t.Errorf("green: %s", got)
	}
	if blue := groupOf(t, groups, "blue"); blue.CostGuessed || blue.PastUnpriced != 0 || len(blue.CostIncomplete) != 0 {
		t.Errorf("a pool known by its label is no guess: %+v", blue)
	}
}

// Grouped by zone, a spot pool scaled to nothing must not get the price of the
// other pool's nodes of the same size.
func TestCost_APoolWithNoNodesLeftHasNoPrice(t *testing.T) {
	zone := costCase{
		by: []string{"zone"},
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "a", "zone", "z1", "pool", "ondemand"),
			onPoints(0, 3, 1, "node", "s1", "zone", "z1", "pool", "spot"),
			onPoints(0, 3, 1, "node", "s2", "zone", "z1", "pool", "spot"),
		},
		sizes: slicesOf(sized(0, 9, "a", small), sized(0, 3, "s1", small), sized(0, 3, "s2", small)),
		live:  map[string]liveNode{"a": at(2, small, "ondemand")},
	}
	group := groupOf(t, zone.groups(t), "z1")
	if got := row(group.Series[len(group.Series)-1].Values); got != "2222222222" || group.PastUnpriced != 2 || len(group.CostIncomplete) != 4 {
		t.Fatalf("%s, %+v", got, group)
	}

	// The same when only the names tell the pools: the store lacks the label.
	named := costCase{
		by: []string{"zone"},
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "gke-c-ondemand-0a1b2c3d-aaaa", "zone", "z1"),
			onPoints(0, 3, 1, "node", "gke-c-ondemand-ffffffff-bbbb", "zone", "z1"),
			onPoints(0, 3, 1, "node", "gke-c-spot-12345678-cccc", "zone", "z1"),
		},
		sizes: slicesOf(sized(0, 9, "gke-c-ondemand-0a1b2c3d-aaaa", small), sized(0, 3, "gke-c-ondemand-ffffffff-bbbb", small),
			sized(0, 3, "gke-c-spot-12345678-cccc", small)),
		live: map[string]liveNode{"gke-c-ondemand-0a1b2c3d-aaaa": {
			price: nodeprice.Price{PerHour: 2}, size: small, named: "gke-c-ondemand",
		}},
	}
	group = groupOf(t, named.groups(t), "z1")
	if got := row(group.Series[len(group.Series)-1].Values); got != "4444222222" || group.PastUnpriced != 1 || group.CostGuessed {
		t.Fatalf("by name: %s, %+v", got, group)
	}
}

// A node group and a Karpenter pool of the same name are two pools.
func TestCost_PoolsOfTheSameNameUnderTwoLabels(t *testing.T) {
	group := groupOf(t, costCase{
		by: []string{"zone"}, pools: []string{"nodegroup", "karpenter"},
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "a", "zone", "z1", "nodegroup", "default"),
			onPoints(0, 9, 1, "node", "b", "zone", "z1", "karpenter", "other"),
			onPoints(0, 3, 1, "node", "gone", "zone", "z1", "karpenter", "default"),
		},
		sizes: slicesOf(sized(0, 9, "a", small), sized(0, 9, "b", small), sized(0, 3, "gone", small)),
		live:  map[string]liveNode{"a": at(2, small, "nodegroup=default"), "b": at(1, small, "karpenter=other")},
	}.groups(t), "z1")
	if got := row(group.Series[len(group.Series)-1].Values); got != "3333333333" || group.PastUnpriced != 1 {
		t.Fatalf("%s, %+v", got, group)
	}
}

// Names too long are cut short: what is left may be two pools'.
func TestCost_ANameTwoPoolsShareTellsNone(t *testing.T) {
	const a, b, gone = "gke-c-longpool-0a1b2c3d-aaaa", "gke-c-longpool-12345678-bbbb", "gke-c-longpool-12345678-cccc"
	c := costCase{
		by:     []string{"zone"},
		labels: []RangeSeries{onPoints(0, 9, 1, "node", a, "zone", "z1"), onPoints(0, 9, 1, "node", b, "zone", "z1"), onPoints(0, 3, 1, "node", gone, "zone", "z1")},
		sizes:  slicesOf(sized(0, 9, a, small), sized(0, 9, b, small), sized(0, 3, gone, small)),
		live: map[string]liveNode{
			a: {price: nodeprice.Price{PerHour: 1}, size: small, named: "gke-c-longpool", pool: "pool=longpool-1"},
			b: {price: nodeprice.Price{PerHour: 3}, size: small, named: "gke-c-longpool", pool: "pool=longpool-2"},
		},
	}
	if group := groupOf(t, c.groups(t), "z1"); !group.CostGuessed {
		t.Fatalf("got %+v", group)
	}
	one := c.live[b]
	one.pool = c.live[a].pool
	c.live[b] = one
	if group := groupOf(t, c.groups(t), "z1"); group.CostGuessed {
		t.Fatalf("one pool: %+v", group)
	}
}

func TestSimilar(t *testing.T) {
	windows, own := without(nodeprice.GapWindows, small, ""), without(nodeprice.GapNotCloud, small, "")
	for name, test := range map[string]struct {
		nodes []liveNode
		want  nodeprice.Price
	}{
		"the average":                       {[]liveNode{at(1, small, ""), at(3, small, ""), at(9, large, "")}, nodeprice.Price{PerHour: 2}},
		"one alike has no price":            {[]liveNode{at(1, small, ""), windows}, nodeprice.Price{Gap: nodeprice.GapUnknownType}},
		"own hardware says nothing of them": {[]liveNode{own, at(1, small, "")}, nodeprice.Price{PerHour: 1}},
		"own hardware only":                 {[]liveNode{own}, nodeprice.Price{Gap: nodeprice.GapNotCloud}},
		"none of the size":                  {[]liveNode{at(1, large, "")}, nodeprice.Price{Gap: nodeprice.GapUnknownType}},
		"a tenth more memory is another machine": {
			[]liveNode{at(1, nodeSize{cpu: 4, memory: 17.6 * gib}, "")}, nodeprice.Price{Gap: nodeprice.GapUnknownType},
		},
	} {
		if got := similar(test.nodes, small); got != test.want {
			t.Errorf("%s: got %+v, want %+v", name, got, test.want)
		}
	}
}

// The sizes come from kube-state-metrics, which may have been away; a scrape
// with honor_labels false names its own node in `node`.
func TestCost_SizesAwayAndNodesRenamed(t *testing.T) {
	exported := func(from, to int) []RangeSeries {
		out := sized(from, to, "ksm", small)
		for i := range out {
			out[i].Labels["exported_node"] = "gone"
		}
		return out
	}
	groups := costCase{
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "ksm", "exported_node", "a", "pool", "blue"),
			onPoints(0, 6, 1, "node", "ksm", "exported_node", "gone", "pool", "blue"),
		},
		sizes: exported(2, 4),
		live:  map[string]liveNode{"a": at(1, small, "pool=blue")},
	}.groups(t)
	if got := costRow(t, groups, "blue"); got != "2222222111" {
		t.Fatalf("got %s", got)
	}
}

func TestCost_WithNoPoolToBeToldTheGroupStandsIn(t *testing.T) {
	c := costCase{
		by: []string{"zone"},
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "ip-1", "zone", "z1"), onPoints(0, 9, 1, "node", "ip-2", "zone", "z1"),
			onPoints(0, 4, 1, "node", "ip-3", "zone", "z1"), onPoints(0, 9, 1, "node", "ip-4", "zone", "z2"),
		},
		sizes: slicesOf(sized(0, 9, "ip-1", small), sized(0, 9, "ip-2", small), sized(0, 4, "ip-3", small), sized(0, 9, "ip-4", small)),
		// Spot and on-demand alike: the average.
		live: map[string]liveNode{"ip-1": at(1, small, ""), "ip-2": at(3, small, ""), "ip-4": at(9, small, "")},
	}
	group := groupOf(t, c.groups(t), "z1")
	if got := row(group.Series[len(group.Series)-1].Values); got != "6666644444" || !group.CostGuessed {
		t.Fatalf("%s, %+v", got, group)
	}
	if groupOf(t, c.groups(t), "z2").CostGuessed {
		t.Error("nobody is gone from the other group")
	}
}

func TestCost_UnpricedNodesMakeThePointIncomplete(t *testing.T) {
	groups := costCase{
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "a", "pool", "blue"), onPoints(5, 9, 1, "node", "win", "pool", "blue"),
			onPoints(0, 4, 1, "node", "c", "pool", "mixed"), onPoints(3, 9, 1, "node", "own", "pool", "mixed"),
			onPoints(0, 9, 1, "node", "win2", "pool", "windows"),
			onPoints(0, 9, 1, "node", "own2", "pool", "own"),
		},
		live: map[string]liveNode{
			"a": at(1, small, "blue"), "win": without(nodeprice.GapWindows, large, "blue"), "win2": without(nodeprice.GapWindows, small, "windows"),
			"c": at(2, small, "mixed"), "own": without(nodeprice.GapNotCloud, small, "mixed"), "own2": without(nodeprice.GapNotCloud, small, "own"),
		},
	}.groups(t)
	blue := groupOf(t, groups, "blue")
	if got := costRow(t, groups, "blue"); got != "1111111111" || len(blue.CostIncomplete) != 5 || blue.CostIncomplete[0] != 5 || blue.PastUnpriced != 0 {
		t.Errorf("%s, %+v", got, blue)
	}
	// Own hardware costs nothing here, and makes nothing incomplete. The cluster
	// still has c, so it stays two points past its last labels (lateLabels).
	if got := costRow(t, groups, "mixed"); got != "2222222000" || len(groupOf(t, groups, "mixed").CostIncomplete) != 0 {
		t.Errorf("mixed: %s", got)
	}
	for _, pool := range []string{"windows", "own"} {
		if groupSeries(t, groups, MetricCost, pool) != nil {
			t.Errorf("%s: a cost without a price", pool)
		}
	}
}

func TestCost_AMachineResizedUnderItsName(t *testing.T) {
	groups := costCase{
		labels: []RangeSeries{onPoints(0, 9, 1, "node", "a", "pool", "blue"), onPoints(0, 9, 1, "node", "b", "pool", "blue")},
		sizes:  slicesOf(sized(0, 4, "a", small), sized(5, 9, "a", large), sized(0, 9, "b", small)),
		live:   map[string]liveNode{"a": at(3, large, "blue"), "b": at(1, small, "blue")},
	}.groups(t)
	if got := costRow(t, groups, "blue"); got != "2222244444" {
		t.Fatalf("got %s", got)
	}
}

func TestCost_GPUsTellMachinesApart(t *testing.T) {
	withGPU := nodeSize{cpu: 4, memory: 16 * gib, gpus: 1}
	groups := costCase{
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "a", "pool", "blue"), onPoints(0, 9, 1, "node", "g", "pool", "blue"),
			onPoints(0, 4, 1, "node", "gone", "pool", "blue"),
		},
		sizes: slicesOf(sized(0, 9, "a", small), sized(0, 9, "g", withGPU), sized(0, 4, "gone", withGPU)),
		live:  map[string]liveNode{"a": at(1, small, "blue"), "g": at(3, withGPU, "blue")},
	}.groups(t)
	if got := costRow(t, groups, "blue"); got != "7777744444" {
		t.Fatalf("got %s", got)
	}
}

func TestCost_WithoutSizesOnlyLiveNodesHaveAPrice(t *testing.T) {
	groups := costCase{
		labels: []RangeSeries{onPoints(0, 9, 1, "node", "a", "pool", "blue"), onPoints(0, 4, 1, "node", "gone", "pool", "blue")},
		live:   map[string]liveNode{"a": at(1, small, "blue")},
	}.groups(t)
	blue := groupOf(t, groups, "blue")
	if got := costRow(t, groups, "blue"); got != "1111111111" || blue.PastUnpriced != 1 || len(blue.CostIncomplete) != 5 {
		t.Fatalf("%s, %+v", got, blue)
	}
}

func TestCost_ANodeNewerThanTheListIsNotGone(t *testing.T) {
	groups := costCase{
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "a", "pool", "blue"), onPoints(9, 9, 1, "node", "new", "pool", "blue"),
			onPoints(9, 9, 1, "node", "new-large", "pool", "blue"),
		},
		sizes: slicesOf(sized(0, 9, "a", small), sized(9, 9, "new", small), sized(9, 9, "new-large", large)),
		live:  map[string]liveNode{"a": at(1, small, "blue")},
	}.groups(t)
	if got, blue := costRow(t, groups, "blue"), groupOf(t, groups, "blue"); got != "1111111112" || blue.PastUnpriced != 0 {
		t.Fatalf("%s, %+v", got, blue)
	}
}

func TestCost_AutopilotNodesAreBilledByPod(t *testing.T) {
	groups := costCase{
		labels: []RangeSeries{
			onPoints(0, 9, 1, "node", "a", "pool", "blue"), onPoints(0, 4, 1, "node", "gk3-c-nap-0a1b2c3d-aaaa", "pool", "blue"),
		},
		sizes: slicesOf(sized(0, 9, "a", small), sized(0, 4, "gk3-c-nap-0a1b2c3d-aaaa", small)),
		live:  map[string]liveNode{"a": at(1, small, "blue")},
	}.groups(t)
	if got, blue := costRow(t, groups, "blue"), groupOf(t, groups, "blue"); got != "1111111111" || len(blue.CostIncomplete) != 5 {
		t.Fatalf("%s, %+v", got, blue)
	}
}

func TestCost_NothingBeforeTheLabels(t *testing.T) {
	groups := costCase{
		labels: []RangeSeries{
			onPoints(0, 3, 1, "node", "a"), onPoints(4, 9, 1, "node", "a", "pool", "blue"), onPoints(6, 7, 1, "node", "b", "pool", "red"),
		},
		sizes: slicesOf(sized(0, 9, "a", small), sized(6, 7, "b", small)),
		live:  map[string]liveNode{"a": at(1, small, "blue"), "c": at(5, small, "red")},
	}.groups(t)
	if got := costRow(t, groups, "blue"); got != "----111111" {
		t.Errorf("blue: %s", got)
	}
	if got := costRow(t, groups, "red"); got != "----005500" {
		t.Errorf("a point without nodes costs nothing: %s", got)
	}
}

func TestCostOf(t *testing.T) {
	spot := at(1, small, "")
	spot.price.Spot = true
	cost := costOf([]liveNode{at(2, small, ""), spot, without(nodeprice.GapWindows, small, ""), without(nodeprice.GapNotCloud, small, "")})
	if cost.PerHour != 3 || cost.Priced != 2 || cost.Spot != 1 || cost.Unpriced[nodeprice.GapWindows] != 1 || len(cost.Unpriced) != 1 {
		t.Fatalf("got %+v", cost)
	}
	if costOf([]liveNode{without(nodeprice.GapNotCloud, small, "")}) != nil {
		t.Fatal("no cloud, no cost")
	}
}

func TestNewNodeFacts(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n"}, Status: corev1.NodeStatus{
		Capacity: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("16Gi"), nvidiaGPU: resource.MustParse("2"),
		},
		Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("3920m")},
	}}
	if got := newNodeFacts(node).size; got != (nodeSize{cpu: 4, memory: 16 * gib, gpus: 2}) {
		t.Fatalf("got %+v", got)
	}
}

// Through the store: a Google cluster, its prices from the built-in table.
func TestNodeGroups_Cost(t *testing.T) {
	f := nodeGroupsFixture(t)
	f.cluster.providerIDs = map[string]string{"node-a": "gce://p/europe-west6-a/node-a", "node-b": "gce://p/europe-west6-a/node-b"}
	f.cluster.nodeLabels["node-a"]["topology.kubernetes.io/region"] = "europe-west6"
	f.cluster.nodeLabels["node-a"]["node.kubernetes.io/instance-type"] = "n2-standard-8"
	f.cluster.nodeLabels["node-b"]["node.kubernetes.io/instance-type"] = "no-such-type"
	got, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey))
	if err != nil {
		t.Fatal(err)
	}
	if got.ClusterCost == nil || got.ClusterCost.Priced != 1 || got.ClusterCost.Unpriced[nodeprice.GapUnknownType] != 1 || got.PricesAsOf == "" {
		t.Fatalf("cluster: %+v, prices of %q", got.ClusterCost, got.PricesAsOf)
	}
	for i, group := range got.History.Groups {
		priced := group.Values[0] == "blue"
		if (got.Costs[i].Priced == 1) != priced {
			t.Errorf("%v now: %+v", group.Values, got.Costs[i])
		}
		cost := groupSeries(t, got.History.Groups, MetricCost, group.Values...)
		if (cost != nil) != priced || (priced && math.Abs(lastOf(cost)-got.Costs[i].PerHour) > 1e-9) {
			t.Errorf("%v over time: %v, now %+v", group.Values, cost, got.Costs[i])
		}
	}
	if exprs := strings.Join(f.query.exprs(), "\n"); !strings.Contains(exprs, `kube_node_status_capacity{resource=~"cpu|memory|nvidia_com_gpu"}`) {
		t.Fatalf("queries:\n%s", exprs)
	}
}

// cloudFixture is nodeGroupsFixture on Google Cloud, both nodes with a price.
func cloudFixture(t *testing.T) *storeFixture {
	t.Helper()
	f := nodeGroupsFixture(t)
	f.cluster.providerIDs = make(map[string]string)
	f.cluster.nodeSizes = make(map[string]nodeSize)
	for name, labels := range f.cluster.nodeLabels {
		f.cluster.providerIDs[name], f.cluster.nodeSizes[name] = "gce://p/europe-west6-a/"+name, large
		labels["topology.kubernetes.io/region"], labels["node.kubernetes.io/instance-type"] = "europe-west6", "n2-standard-8"
	}
	return f
}

// Every pool label is asked for, by kube-state-metrics' name when no live node
// has it: else a pool scaled to nothing passes for an unknown one.
func TestNodeGroups_PoolLabelsNoLiveNodeHasAreRead(t *testing.T) {
	f := cloudFixture(t)
	if _, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey)); err != nil {
		t.Fatal(err)
	}
	exprs := f.query.exprs()
	i := slices.IndexFunc(exprs, func(expr string) bool { return strings.HasSuffix(expr, "(kube_node_labels)") })
	if i < 0 {
		t.Fatalf("queries: %v", exprs)
	}
	for _, key := range nodeprice.PoolLabels {
		if !strings.Contains(exprs[i], kubeStateLabel(key)) {
			t.Errorf("%s is not read: %s", key, exprs[i])
		}
	}
}

func TestNodeGroups_CostWithoutTheSizes(t *testing.T) {
	f := cloudFixture(t)
	f.query.failRange("kube_node_status_capacity", &QueryError{Reason: ReasonError, Code: 500, FromStore: true})
	got, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey))
	if err != nil || !got.History.Partial || len(got.History.Groups) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, group := range got.History.Groups {
		if cost := groupSeries(t, got.History.Groups, MetricCost, group.Values...); !(lastOf(cost) > 0) {
			t.Errorf("%v: the live nodes keep their price: %v", group.Values, cost)
		}
	}
}

// The cluster's cost is all its nodes', the groups' only of those returned.
func TestCost_MoreGroupsThanReturned(t *testing.T) {
	nodes, series := make(map[string]liveNode), []RangeSeries(nil)
	for i := range 60 {
		name := fmt.Sprintf("node-%d", i)
		nodes[name] = at(1, small, "")
		series = append(series, onPoints(0, 9, 1, "node", name, "pool", name))
	}
	groups := costCase{labels: series, live: nodes}.groups(t)
	if len(groups) != maxNodeGroups {
		t.Fatalf("%d groups", len(groups))
	}
	live := liveOf(nodes)
	for _, s := range series {
		live.label(s.Labels["node"], "pool", s.Labels["pool"])
	}
	out := &NodeGroups{History: &History{Groups: groups}}
	out.addCosts(live, []string{"pool"})
	if out.ClusterCost.PerHour != 60 || len(out.Costs) != maxNodeGroups || out.Costs[0].PerHour != 1 {
		t.Fatalf("cluster %+v, %d groups", out.ClusterCost, len(out.Costs))
	}
}

func TestNodeGroups_NoCostOffACloud(t *testing.T) {
	f := nodeGroupsFixture(t)
	got, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey))
	if err != nil || got.ClusterCost != nil || got.Costs != nil || got.PricesAsOf != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if strings.Contains(strings.Join(f.query.exprs(), "\n"), "kube_node_status_capacity") {
		t.Fatal("the sizes are read for the cost only")
	}
}

func slicesOf(parts ...[]RangeSeries) []RangeSeries {
	var out []RangeSeries
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

// node_groups_test.go — node labels found in the store by their values, and
// the nodes' series laid out by the group each node was in at each point.
package metricsstore

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	poolKey   = "cloud.google.com/gke-nodepool"
	poolLabel = "label_cloud_google_com_gke_nodepool"
	zoneKey   = "topology.kubernetes.io/zone"
	zoneLabel = "label_topology_kubernetes_io_zone"
)

func labelsOf(pairs ...string) map[string]string { return sample(0, pairs...).Labels }

func TestKubeStateLabel(t *testing.T) {
	for key, want := range map[string]string{
		poolKey:                            poolLabel,
		"node.kubernetes.io/instance-type": "label_node_kubernetes_io_instance_type",
		"myTeam":                           "label_my_team",
	} {
		if got := kubeStateLabel(key); got != want {
			t.Errorf("%s: got %s, want %s", key, got, want)
		}
	}
}

func TestMatchNodeLabels(t *testing.T) {
	nodes := map[string]map[string]string{
		"n1": {poolKey: "blue", zoneKey: "a", "team": "core", "node-role.kubernetes.io/worker": ""},
		"n2": {poolKey: "green", zoneKey: "a", "team": "core"},
		"n3": {zoneKey: "b", "team": "core"},
	}
	find := func(t *testing.T, series []Sample, key string) NodeLabel {
		t.Helper()
		for _, label := range matchNodeLabels(nodes, series) {
			if label.Key == key {
				return label
			}
		}
		t.Fatalf("%s is not listed", key)
		return NodeLabel{}
	}
	node := func(name string, pairs ...string) Sample {
		return sample(1, append([]string{"__name__", "kube_node_labels", "node", name, "job", "core"}, pairs...)...)
	}

	t.Run("under kube-state-metrics' name", func(t *testing.T) {
		series := []Sample{node("n1", poolLabel, "blue"), node("n2", poolLabel, "green"), node("n3")}
		if got := find(t, series, poolKey); got.StoreLabel != poolLabel || got.Groups != 3 {
			t.Fatalf("got %+v", got)
		}
		if got := find(t, series, zoneKey); got.StoreLabel != "" || got.Groups != 2 {
			t.Fatalf("a label the store does not have: %+v", got)
		}
	})
	t.Run("renamed by the scrape", func(t *testing.T) {
		series := []Sample{node("n1", "gke_nodepool", "blue"), node("n2", "gke_nodepool", "green"), node("n3")}
		if got := find(t, series, poolKey); got.StoreLabel != "gke_nodepool" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("both: kube-state-metrics' is taken", func(t *testing.T) {
		series := []Sample{
			node("n1", "gke_nodepool", "blue", poolLabel, "blue"), node("n2", "gke_nodepool", "green", poolLabel, "green"), node("n3"),
		}
		if got := find(t, series, poolKey); got.StoreLabel != poolLabel {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("another label that differs on one node is not it", func(t *testing.T) {
		series := []Sample{node("n1", "zone", "a"), node("n2", "zone", "a"), node("n3", "zone", "c")}
		if got := find(t, series, zoneKey); got.StoreLabel != "" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a node relabelled since the scrape does not hide the label", func(t *testing.T) {
		series := []Sample{node("n1", zoneLabel, "a"), node("n2", zoneLabel, "a"), node("n3", zoneLabel, "c")}
		if got := find(t, series, zoneKey); got.StoreLabel != zoneLabel {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("one node right is enough under kube-state-metrics' name", func(t *testing.T) {
		two := map[string]map[string]string{"n1": {"pool": "blue"}, "n2": {"pool": "green"}}
		series := []Sample{node("n1", "label_pool", "blue"), node("n2", "label_pool", "red")}
		if got := matchNodeLabels(two, series); got[0].StoreLabel != "label_pool" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a value every node shares matches no other label by chance", func(t *testing.T) {
		if got := find(t, []Sample{node("n1", "label_env", "core"), node("n2", "label_env", "core"), node("n3", "label_env", "core")}, "team"); got.StoreLabel != "" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("one value everywhere under the end of kube-state-metrics' name", func(t *testing.T) {
		one := map[string]map[string]string{"n1": {poolKey: "blue"}, "n2": {poolKey: "blue"}}
		series := []Sample{node("n1", "gke_nodepool", "blue"), node("n2", "gke_nodepool", "blue")}
		if got := matchNodeLabels(one, series); got[0].StoreLabel != "gke_nodepool" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("the scrape's own labels never match", func(t *testing.T) {
		if got := find(t, []Sample{node("n1"), node("n2"), node("n3")}, "team"); got.StoreLabel != "" {
			t.Fatalf("job matched a label with the same value: %+v", got)
		}
	})
	t.Run("the node named by exported_node", func(t *testing.T) {
		series := []Sample{
			node("ksm", "exported_node", "n1", poolLabel, "blue"), node("ksm", "exported_node", "n2", poolLabel, "green"),
		}
		if got := find(t, series, poolKey); got.StoreLabel != poolLabel {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a label empty everywhere is not offered", func(t *testing.T) {
		for _, label := range matchNodeLabels(nodes, nil) {
			if label.Key == "node-role.kubernetes.io/worker" {
				t.Fatal("no store can tell it from an absent one")
			}
		}
	})
}

// groupWindow is ten points, one a minute, from 0.
func groupWindow() historyWindow {
	return historyWindow{
		r: Range{Start: time.Unix(0, 0), End: time.Unix(540, 0), Step: time.Minute}, points: 10,
		rateWindow: "120s", rateSeconds: 120, ratePoints: 2, peakWindow: "60s",
	}
}

// live is the cluster's nodes now.
func live(names ...string) *liveNodes {
	nodes := make(map[string]liveNode)
	for _, name := range names {
		nodes[name] = liveNode{}
	}
	return liveOf(nodes)
}

// liveOf are nodes with nothing labelled yet.
func liveOf(nodes map[string]liveNode) *liveNodes {
	out := &liveNodes{nodes: make(map[string]liveNode), labelled: make(map[string][]string)}
	for name, node := range nodes {
		node.index = len(out.nodes)
		out.nodes[name] = node
	}
	return out
}

func (l *liveNodes) label(node, label, value string) {
	if l.labelled[label] == nil {
		l.labelled[label] = make([]string, len(l.nodes))
	}
	l.labelled[label][l.nodes[node].index] = value
}

// onPoints is a series with value at the points from..to.
func onPoints(from, to int, value float64, labels ...string) RangeSeries {
	s := RangeSeries{Labels: labelsOf(labels...)}
	for i := from; i <= to; i++ {
		s.Points = append(s.Points, Point{T: float64(i * 60), V: value})
	}
	return s
}

// cpuGroups sums per-node CPU series (named by `node`) over the members' groups.
func cpuGroups(members *groupMembers, series ...RangeSeries) []NodeGroup {
	groups, _ := members.sum(map[Metric]nodeValues{
		MetricCPU: layOut(series, members.w, newUsageNodes(nil, nil, members.has, nil, members.w).of),
	}, maxNodeGroups)
	return groups
}

func groupSeries(t *testing.T, groups []NodeGroup, metric Metric, values ...string) []float64 {
	t.Helper()
	for _, group := range groups {
		if slices.Equal(group.Values, values) {
			for _, s := range group.Series {
				if s.Metric == metric {
					return s.Values
				}
			}
			return nil
		}
	}
	t.Fatalf("no group %v in %+v", values, groups)
	return nil
}

// row prints values compactly: "-" for no value.
func row(values []float64) string {
	var b strings.Builder
	for _, v := range values {
		if math.IsNaN(v) {
			b.WriteByte('-')
		} else {
			b.WriteByte(byte('0' + int(v)))
		}
	}
	return b.String()
}

func TestGroupMembers_NodesMoveBetweenGroups(t *testing.T) {
	w := groupWindow()
	members := newGroupMembers([]RangeSeries{
		onPoints(0, 9, 1, "node", "stays", "pool", "blue"),
		onPoints(0, 4, 1, "node", "relabelled", "pool", "blue"),
		onPoints(5, 9, 1, "node", "relabelled", "pool", "green"),
		onPoints(0, 2, 1, "node", "removed", "pool", "red"),
		onPoints(0, 9, 1, "node", "bare"),
	}, []string{"pool"}, nil, w)
	groups := cpuGroups(members,
		onPoints(0, 9, 1, "node", "stays"), onPoints(0, 9, 2, "node", "relabelled"),
		onPoints(0, 2, 3, "node", "removed"), onPoints(0, 9, 4, "node", "bare"), onPoints(0, 9, 5, "node", "stranger"))
	if members.since != 0 || len(groups) != 4 {
		t.Fatalf("since %d, groups %+v", members.since, groups)
	}
	for pool, want := range map[string]string{"blue": "3333311111", "green": "-----22222", "red": "333-------", "": "4444444444"} {
		if got := row(groupSeries(t, groups, MetricCPU, pool)); got != want {
			t.Errorf("pool %q: got %s, want %s", pool, got, want)
		}
	}
	for _, group := range groups {
		if want := map[string]int{"blue": 1, "green": 1, "red": 0, "": 1}[group.Values[0]]; group.Nodes != want {
			t.Errorf("pool %q: %d nodes now, want %d", group.Values[0], group.Nodes, want)
		}
	}
}

func TestGroupMembers_NothingBeforeTheLabelReachedTheStore(t *testing.T) {
	w := groupWindow()
	members := newGroupMembers([]RangeSeries{
		onPoints(0, 3, 1, "node", "a"), onPoints(4, 9, 1, "node", "a", "pool", "blue"),
		onPoints(0, 9, 1, "node", "b"),
	}, []string{"pool"}, nil, w)
	groups := cpuGroups(members, onPoints(0, 9, 1, "node", "a"), onPoints(0, 9, 2, "node", "b"))
	if members.since != 4 {
		t.Fatalf("since: got %d, want 4", members.since)
	}
	if got := row(groupSeries(t, groups, MetricCPU, "blue")); got != "----111111" {
		t.Errorf("blue: %s", got)
	}
	if got := row(groupSeries(t, groups, MetricCPU, "")); got != "----222222" {
		t.Errorf("earlier points must not pass for nodes without the label: %s", got)
	}
}

func TestGroupMembers_SeveralLabelsMakeOneGroupPerCombination(t *testing.T) {
	w := groupWindow()
	members := newGroupMembers([]RangeSeries{
		onPoints(0, 9, 1, "node", "a", "pool", "blue", "zone", "z1"),
		onPoints(0, 9, 1, "node", "b", "pool", "blue", "zone", "z2"),
		onPoints(0, 9, 1, "node", "c", "pool", "blue", "zone", "z2"),
	}, []string{"pool", "zone"}, nil, w)
	groups, total := members.sum(nil, maxNodeGroups)
	if total != 2 || !slices.Equal(groups[0].Values, []string{"blue", "z2"}) || groups[0].Nodes != 2 ||
		!slices.Equal(groups[1].Values, []string{"blue", "z1"}) {
		t.Fatalf("got %+v", groups)
	}

	// Only the groups with the most nodes are summed; the total counts them all.
	if groups, total = members.sum(nil, 1); total != 2 || len(groups) != 1 || groups[0].Values[1] != "z2" {
		t.Fatalf("limit: %+v of %d", groups, total)
	}

	// Data starts once every label is exported.
	late := newGroupMembers([]RangeSeries{
		onPoints(0, 5, 1, "node", "a", "pool", "blue"), onPoints(6, 9, 1, "node", "a", "pool", "blue", "zone", "z1"),
	}, []string{"pool", "zone"}, nil, w)
	if groups, _ = late.sum(nil, maxNodeGroups); late.since != 6 || len(groups) != 1 {
		t.Fatalf("since %d, groups %+v", late.since, groups)
	}
}

func TestGroupMembers_ALabelThatComesWithANewNodeHidesNothing(t *testing.T) {
	w := groupWindow()
	members := newGroupMembers([]RangeSeries{
		onPoints(0, 9, 1, "node", "a", "zone", "z1"), onPoints(5, 9, 1, "node", "b", "zone", "z1", "gpu", "true"),
	}, []string{"zone", "gpu"}, nil, w)
	groups := cpuGroups(members, onPoints(0, 9, 1, "node", "a"), onPoints(5, 9, 2, "node", "b"))
	if got := row(groupSeries(t, groups, MetricCPU, "z1", "")); members.since != 0 || got != "1111111111" {
		t.Fatalf("since %d, the nodes without a GPU: %s", members.since, got)
	}
}

func TestGroupMembers_KeepsTheGroupWhileKubeStateMetricsIsAway(t *testing.T) {
	w := groupWindow()
	members := newGroupMembers([]RangeSeries{
		onPoints(0, 2, 1, "node", "a", "pool", "blue"), onPoints(7, 8, 1, "node", "a", "pool", "blue"),
	}, []string{"pool"}, nil, w)
	groups := cpuGroups(members, onPoints(0, 9, 1, "node", "a"))
	if got := row(groupSeries(t, groups, MetricCPU, "blue")); got != "1111111111" || groups[0].Nodes != 1 {
		t.Fatalf("got %s, %d nodes", got, groups[0].Nodes)
	}
}

func TestGroupMembers_AReplacedNodeAndItsReplacement(t *testing.T) {
	w := groupWindow()
	members := newGroupMembers([]RangeSeries{
		onPoints(0, 4, 1, "node", "old", "pool", "blue"), onPoints(5, 9, 1, "node", "new", "pool", "blue"),
	}, []string{"pool"}, live("new"), w)
	members.addRecent([]RangeSeries{
		onPoints(0, 6, 1, "node", "old", "pool", "blue"), onPoints(5, 9, 1, "node", "new", "pool", "blue"),
		onPoints(7, 7, 1, "node", "brief", "pool", "blue"), // came and left between two points
		onPoints(7, 7, 1, "node", "alone", "pool", "red"),
	})
	hosts := newUsageNodes(nil, nil, members.has, nil, w)
	groups, total := members.sum(map[Metric]nodeValues{
		// The last peak of the old node is still there one point after it is gone.
		MetricMemory: layOut([]RangeSeries{onPoints(0, 5, 4, "node", "old"), onPoints(5, 9, 4, "node", "new")}, w, hosts.of),
		// Averages over the rate window: each node has its share of it.
		MetricCPU: layOut([]RangeSeries{
			onPoints(0, 4, 4, "node", "old"), onPoints(5, 5, 3, "node", "old"),
			onPoints(5, 5, 1, "node", "new"), onPoints(6, 9, 4, "node", "new"),
			onPoints(7, 7, 2, "node", "brief"), onPoints(7, 7, 9, "node", "alone"),
		}, w, hosts.of),
	}, maxNodeGroups)
	if got := row(groupSeries(t, groups, MetricMemory, "blue")); got != "4444444444" || groups[0].Nodes != 1 {
		t.Errorf("memory: got %s, %d nodes", got, groups[0].Nodes)
	}
	if got := row(groupSeries(t, groups, MetricCPU, "blue")); got != "4444444644" {
		t.Errorf("CPU: got %s", got)
	}
	if total != 1 {
		t.Errorf("a pool that was there at no point is no group: %d", total)
	}
}

func TestGroupMembers_ALabelTheNewNodeGetsAMomentLater(t *testing.T) {
	w := groupWindow()
	stays := onPoints(0, 9, 1, "node", "a", "zone", "z1")
	labels := []string{"zone", "gpu"}
	since := func(live *liveNodes, series ...RangeSeries) int {
		return newGroupMembers(append(series, stays), labels, live, w).since
	}
	if got := since(nil, onPoints(4, 5, 1, "node", "b", "zone", "z1"), onPoints(6, 9, 1, "node", "b", "zone", "z1", "gpu", "true")); got != 0 {
		t.Errorf("found by a device plugin after the node joined: %d", got)
	}
	if got := since(nil, onPoints(0, 5, 1, "node", "b", "zone", "z1"), onPoints(6, 9, 1, "node", "b", "zone", "z1", "gpu", "true")); got != 6 {
		t.Errorf("exported for a node that was there: %d", got)
	}
	// The label is at no point yet.
	now := live("a", "b")
	now.label("b", "gpu", "true")
	if got := since(now); got != 0 {
		t.Errorf("on a node that joined after the last point: %d", got)
	}
	now.label("a", "gpu", "true")
	if got := since(now); got != w.points {
		t.Errorf("just exported: %d", got)
	}
}

func TestGroupMembers_LateLabelsOfANodeTheClusterHas(t *testing.T) {
	w := groupWindow()
	series := []RangeSeries{
		onPoints(0, 9, 1, "node", "a", "pool", "blue"), onPoints(0, 8, 1, "node", "b", "pool", "blue"),
	}
	groups, _ := newGroupMembers(series, []string{"pool"}, live("a", "b"), w).sum(nil, maxNodeGroups)
	if groups[0].Nodes != 2 {
		t.Fatalf("one shard of kube-state-metrics missed the last point: %d nodes", groups[0].Nodes)
	}
	groups, _ = newGroupMembers(series, []string{"pool"}, live("a"), w).sum(nil, maxNodeGroups)
	if groups[0].Nodes != 1 {
		t.Fatalf("a removed node: %d nodes", groups[0].Nodes)
	}
}

func TestGroupMembers_NodesWithoutUsageAreCounted(t *testing.T) {
	members := newGroupMembers([]RangeSeries{
		onPoints(0, 9, 1, "node", "linux", "pool", "blue"), onPoints(0, 9, 1, "node", "windows", "pool", "blue"),
	}, []string{"pool"}, nil, groupWindow())
	if group := cpuGroups(members, onPoints(0, 9, 1, "node", "linux"))[0]; group.Nodes != 2 || group.WithoutUsage != 1 {
		t.Fatalf("got %+v", group)
	}
}

func TestUsageNodes_AnAddressThatChangedHands(t *testing.T) {
	w := groupWindow()
	members := newGroupMembers([]RangeSeries{
		onPoints(0, 4, 1, "node", "old", "pool", "blue"), onPoints(5, 9, 1, "node", "new", "pool", "green"),
	}, []string{"pool"}, nil, w)
	index := newTestIndex([]string{"new"}, map[string]string{"10.0.0.5": "new"})
	const instance = "10.0.0.5:9100"
	usage := func(uname, info []RangeSeries) nodeValues {
		return layOut([]RangeSeries{onPoints(0, 9, 1, "instance", instance)}, w, newUsageNodes(uname, info, members.has, index, w).of)
	}
	uname := []RangeSeries{
		onPoints(0, 4, 1, "instance", instance, "nodename", "old"), onPoints(5, 9, 1, "instance", instance, "nodename", "new"),
	}
	if cpu := usage(uname, nil); row(cpu["old"]) != "11111-----" || row(cpu["new"]) != "-----11111" {
		t.Fatalf("by hostname: %v", cpu)
	}

	// An earlier host nobody knows is not the address' node of today.
	uname[0].Labels["nodename"] = "a-vm-outside"
	if cpu := usage(uname, nil); row(cpu["new"]) != "-----11111" || len(cpu) != 1 {
		t.Fatalf("an unknown host: %v", cpu)
	}

	// kube-state-metrics knows the removed node's address, whatever hostname it had.
	info := []RangeSeries{
		onPoints(0, 4, 1, "node", "old", "internal_ip", "10.0.0.5"), onPoints(5, 9, 1, "node", "new", "internal_ip", "10.0.0.5"),
	}
	if cpu := usage(uname, info); row(cpu["old"]) != "11111-----" || row(cpu["new"]) != "-----11111" {
		t.Fatalf("by address: %v", cpu)
	}
}

// nodeGroupsFixture is a store that has pools for nodes a and b.
func nodeGroupsFixture(t *testing.T) *storeFixture {
	t.Helper()
	f := historyFixture(t, nil)
	f.cluster.nodeLabels = map[string]map[string]string{
		"node-a": {poolKey: "blue", zoneKey: "z1"}, "node-b": {poolKey: "green", zoneKey: "z1"},
	}
	f.query.answer("", nodeLabelsInstant, sample(1, "node", "node-a", poolLabel, "blue"), sample(1, "node", "node-b", poolLabel, "green"))
	at := newHistoryWindow(time.Hour, f.clock.Now(), f.store.opts.Config).r.End.Unix()
	now := func(value float64, labels ...string) RangeSeries {
		return RangeSeries{Labels: labelsOf(labels...), Points: []Point{{T: float64(at), V: value}}}
	}
	f.query.answerRange("(kube_node_labels)", now(1, "node", "node-a", poolLabel, "blue"), now(1, "node", "node-b", poolLabel, "green"))
	f.query.answerRange("container_cpu_usage_seconds_total{id=\"/\"}", now(2, "node", "node-a"), now(3, "node", "node-b"))
	f.query.answerRange("node_cpu_seconds_total", now(2, "node", "node-a"), now(3, "node", "node-b"))
	f.query.answerRange("kube_node_status_allocatable", now(8, "node", "node-a", "resource", "cpu"))
	// As from a scrape with honor_labels false: `node` is kube-state-metrics' own.
	f.query.answerRange("kube_pod_container_resource_requests",
		now(4, "node", "node-b", "exported_node", "node-a", "resource", "cpu"),
		now(9, "node", "node-b", "resource", "cpu")) // pods on no node yet
	return f
}

func groupsRequest(labels ...string) NodeGroupsRequest {
	return NodeGroupsRequest{Labels: labels, Window: time.Hour}
}

func lastOf(values []float64) float64 {
	if len(values) == 0 {
		return math.NaN()
	}
	return values[len(values)-1]
}

func TestNodeGroups(t *testing.T) {
	f := nodeGroupsFixture(t)
	got, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey))
	if err != nil || got.History.Status != StatusStore || len(got.Missing) != 0 || got.History.GroupsTotal != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	groups := got.History.Groups
	for metric, want := range map[Metric]float64{MetricCPU: 2, MetricCPUAllocatable: 8, MetricCPURequests: 4} {
		if value := lastOf(groupSeries(t, groups, metric, "blue")); value != want {
			t.Errorf("metric %d: got %v, want %v", metric, value, want)
		}
	}
	if value := lastOf(groupSeries(t, groups, MetricCPU, "green")); value != 3 {
		t.Errorf("green: %v", value)
	}
	exprs := strings.Join(f.query.exprs(), "\n")
	if !strings.Contains(exprs, `max by (node, exported_node, `+poolLabel+`) (kube_node_labels)`) ||
		!strings.Contains(exprs, `sum by (node, exported_node, resource) (max by (namespace, exported_namespace, pod, container, node, exported_node, resource)`) {
		t.Fatalf("queries:\n%s", exprs)
	}
	if groupSeries(t, groups, MetricCPURequests, "green") != nil {
		t.Error("the requests are another node's than the one kube-state-metrics runs on")
	}

	calls := f.query.rangeCalls.Load()
	if _, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey)); err != nil || f.query.rangeCalls.Load() != calls {
		t.Fatal("the same groups within one step are served from the cache")
	}
	if f.cluster.nodeLabelsCalls.Load() != 1 {
		t.Fatal("the nodes' labels are read once")
	}
}

func TestNodeGroups_OnlyTheNewestResultIsKept(t *testing.T) {
	f := nodeGroupsFixture(t)
	for range 3 {
		if _, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey)); err != nil {
			t.Fatal(err)
		}
		f.clock.advance(podStep(f))
	}
	if n := f.store.history.countCluster("c1"); n != 1 {
		t.Fatalf("%d results of the same groups kept", n)
	}
}

func TestHistoryCache_ASlowResultDoesNotReplaceALaterOne(t *testing.T) {
	cache := newHistoryCache(4, 1)
	later, earlier := historyKey{cluster: "c1", end: 130}, historyKey{cluster: "c1", end: 100}
	cache.addNewestLocked(later, &History{})
	cache.addNewestLocked(earlier, &History{})
	if keys := cache.results.Keys(); !slices.Equal(keys, []historyKey{later}) {
		t.Fatalf("kept %+v", keys)
	}
}

func TestNodeGroups_LabelsNewerThanTheLastPoint(t *testing.T) {
	f := nodeGroupsFixture(t)
	f.query.answerRange("(kube_node_labels)", RangeSeries{Labels: labelsOf("node", "node-a"), Points: []Point{{T: float64(f.clock.Now().Unix()), V: 1}}})
	got, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey))
	if err != nil || !got.History.LabelsPending || len(got.Missing) != 0 || len(got.History.Groups) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestNodeGroups_TooManyLabelsToRead(t *testing.T) {
	f := nodeGroupsFixture(t)
	f.query.fail("", nil)
	f.query.fail("prometheus-operated", &QueryError{Reason: ReasonError, FromStore: true, Oversized: true})
	labels, err := f.store.NodeLabels(context.Background(), "c1", nil)
	if err != nil || !labels.TooLarge {
		t.Fatalf("labels: %+v, %v", labels, err)
	}
	if got, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey)); err != nil || !got.History.TooLarge || len(got.Missing) != 0 {
		t.Fatalf("groups: %+v, %v", got, err)
	}
}

func TestNodeGroups_MissingLabelsAreNamedAndNothingIsQueried(t *testing.T) {
	f := nodeGroupsFixture(t)
	calls := f.query.rangeCalls.Load()
	got, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey, zoneKey, "no-such-label"))
	if err != nil || !slices.Equal(got.Missing, []string{zoneKey, "no-such-label"}) || !got.NodeStateMetrics || len(got.History.Groups) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if f.query.rangeCalls.Load() != calls {
		t.Fatal("nothing to query without the labels")
	}
}

func TestNodeLabels_TellsKubeStateMetricsFromItsLabels(t *testing.T) {
	f := nodeGroupsFixture(t)
	f.query.answer("", nodeLabelsInstant)
	got, err := f.store.NodeLabels(context.Background(), "c1", nil)
	if err != nil || got.NodeStateMetrics || len(got.Labels) != 2 || got.Labels[0].StoreLabel != "" {
		t.Fatalf("no kube-state-metrics: %+v, %v", got, err)
	}
	f.store.Invalidate("c1")
	f.store.Get(context.Background(), "c1")
	f.query.answer("", nodeInfoCount, sample(2))
	if got, err = f.store.NodeLabels(context.Background(), "c1", nil); err != nil || !got.NodeStateMetrics {
		t.Fatalf("kube-state-metrics without labels: %+v, %v", got, err)
	}
}

func TestNodeLabels_CallersReadWhereScoutMayNotList(t *testing.T) {
	f := nodeGroupsFixture(t)
	fallback := &fakeCluster{nodeLabels: f.cluster.nodeLabels}
	f.cluster.nodeLabels = nil
	f.cluster.nodeLabelsErr = apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "", errors.New("no"))
	if _, err := f.store.NodeLabels(context.Background(), "c1", nil); err == nil {
		t.Fatal("without a fallback the refusal is an error")
	}
	got, err := f.store.NodeLabels(context.Background(), "c1", fallback)
	if err != nil || len(got.Labels) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestNodeGroups_FailuresAreTheHistorys(t *testing.T) {
	f := nodeGroupsFixture(t)
	f.query.failRange("kube_node_status_allocatable", &QueryError{Reason: ReasonError, Code: 500, FromStore: true})
	got, err := f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey))
	if err != nil || !got.History.Partial || len(got.History.Groups) != 2 {
		t.Fatalf("a secondary query: %+v, %v", got, err)
	}
	f.clock.advance(podStep(f))
	f.query.failRange("(kube_node_labels)", &QueryError{Reason: ReasonError, Code: 422, FromStore: true})
	if got, err = f.store.NodeGroups(context.Background(), "c1", groupsRequest(poolKey)); err != nil || !got.History.TooLarge {
		t.Fatalf("a refusal is too large: %+v, %v", got, err)
	}
}

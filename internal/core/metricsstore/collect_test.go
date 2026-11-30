// collect_test.go — node resolution against this cluster's nodes and the
// assembly of one collection from the answers stores give (shapes seen on the
// live clusters), including a store that also holds another cluster.
package metricsstore

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestNodeResolver_Chain(t *testing.T) {
	uname := []Sample{sample(1, "instance", "10.0.0.2:9100", "nodename", "node-b")}
	index := newTestIndex([]string{"node-a", "node-b", "node-c"}, map[string]string{"10.0.0.4": "node-d"})
	resolver := newNodeResolver(uname, index)
	cases := []struct {
		labels []string
		want   string
		ok     bool
	}{
		{[]string{"node", "node-a", "instance", "10.0.0.1:9100"}, "node-a", true}, // node label first
		{[]string{"instance", "10.0.0.2:9100"}, "node-b", true},                   // node_uname_info nodename
		{[]string{"instance", "node-c"}, "node-c", true},                          // a bare name: plain-chart cAdvisor
		{[]string{"instance", "10.0.0.4:9100"}, "node-d", true},                   // by address
		{[]string{"node", "other-cluster-node"}, "", false},                       // not a node of this cluster
	}
	for _, c := range cases {
		got, ok := resolver.resolve(sample(0, c.labels...).Labels)
		if got != c.want || ok != c.ok {
			t.Errorf("%v: got %q/%v, want %q/%v", c.labels, got, ok, c.want, c.ok)
		}
	}
	if !resolver.missed {
		t.Fatal("an unknown node must be reported for a rebuild")
	}
	blind := newNodeResolver(nil, nil)
	if got, ok := blind.resolve(sample(0, "node", "any").Labels); !ok || got != "any" {
		t.Fatalf("without an index names are taken as they come: %q/%v", got, ok)
	}
	if _, ok := blind.resolve(sample(0, "instance", "10.0.0.4:9100").Labels); ok {
		t.Fatal("without an index an address cannot be resolved")
	}
}

// TestNodeResolver_HostnameIsNotTheNodeName: a node registered under its FQDN
// reports the short hostname in node_uname_info.
func TestNodeResolver_HostnameIsNotTheNodeName(t *testing.T) {
	const fqdn = "node-a.example.com"
	uname := []Sample{
		sample(1, "instance", "10.0.0.1", "nodename", "node-a"),         // the Hostname address, instance without a port
		sample(1, "instance", "10.0.0.2:9100", "nodename", "renamed"),   // known by the instance's host only
		sample(1, "instance", "10.0.0.9:9100", "nodename", "host-away"), // a machine outside the cluster
	}
	index := newTestIndex(nil, map[string]string{"node-a": fqdn, "10.0.0.1": fqdn, "10.0.0.2": "node-b.example.com"})
	resolver := newNodeResolver(uname, index)
	for instance, want := range map[string]string{"10.0.0.1": fqdn, "10.0.0.2:9100": "node-b.example.com"} {
		if got, ok := resolver.resolve(sample(0, "instance", instance).Labels); !ok || got != want {
			t.Errorf("%s: got %q/%v, want %q", instance, got, ok, want)
		}
	}
	if resolver.missed {
		t.Fatal("a resolved series must not ask for a rebuild")
	}
	if _, ok := resolver.resolve(sample(0, "instance", "10.0.0.9:9100").Labels); ok || !resolver.missed {
		t.Fatal("an unknown hostname stays outside the cluster and is reported for a rebuild")
	}
	kubelets := []Sample{sample(1, "instance", "10.0.0.9:9100")}
	if got := foreignKubelets(kubelets, resolver); got != 1 {
		t.Fatalf("an unknown hostname still counts as a foreign kubelet: %d", got)
	}
	blind := newNodeResolver(uname, nil)
	if got, ok := blind.resolve(sample(0, "instance", "10.0.0.1").Labels); !ok || got != "node-a" {
		t.Fatalf("without an index the hostname is taken as it comes: %q/%v", got, ok)
	}
}

// TestCollect_FQDNNodesFromNodeExporter: the shape of a real cluster —
// node_exporter only with a bare IP in `instance`, the short hostname in
// node_uname_info — covers the nodes instead of leaving only the PVCs.
func TestCollect_FQDNNodesFromNodeExporter(t *testing.T) {
	const fqdn = "node-a.example.com"
	now := time.Unix(1_800_000_000, 0)
	q := newFakeQuerier()
	q.answer("", "node_cpu_seconds_total", sample(2.5, "instance", "10.0.0.1"))
	q.answer("", "node_memory_MemTotal_bytes", sample(4e9, "instance", "10.0.0.1"))
	q.answer("", "timestamp(node_memory_MemAvailable_bytes", sample(float64(now.Unix()-10), "instance", "10.0.0.1"))
	q.answer("", "node_uname_info", sample(1, "instance", "10.0.0.1", "nodename", "node-a"))
	q.answer("", "node_filesystem_size_bytes", sample(500e9, "instance", "10.0.0.1", "mountpoint", "/"))
	q.answer("", "node_filesystem_avail_bytes{", sample(200e9, "instance", "10.0.0.1", "mountpoint", "/"))
	q.answer("", "timestamp(node_filesystem_avail_bytes", sample(float64(now.Unix()-10), "instance", "10.0.0.1"))
	q.answer("", "kubelet_node_name", sample(1, "instance", "10.0.0.1:10250", "node", fqdn))
	index := newTestIndex(nil, map[string]string{"node-a": fqdn, "10.0.0.1": fqdn})
	result, _, err := newTestCollector(q, index, now).collect(context.Background(), FamilyNone)
	if err != nil {
		t.Fatal(err)
	}
	node := result.Nodes[fqdn]
	if !node.HasCPUMemory || !node.HasFS || result.foreignKubelets != 0 {
		t.Fatalf("node %+v, foreign kubelets %d", node, result.foreignKubelets)
	}
	if result.nodeMatchers[fqdn].cpuMem != `instance="10.0.0.1"` {
		t.Fatalf("the node's history needs its matcher: %+v", result.nodeMatchers[fqdn])
	}
}

// TestSampleFresh: the same answer on every architecture, including times a
// nanosecond int64 cannot hold and values that are no time at all.
func TestSampleFresh(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cases := []struct {
		name    string
		seconds float64
		want    bool
	}{
		{"just taken", float64(now.Unix() - 10), true},
		{"fraction of a second", float64(now.Unix()) - 0.5, true},
		{"older than staleAfter", float64(now.Unix() - 600), false},
		{"in the future", float64(now.Unix() + 60), true},
		{"past the year 2262", 200e9, true},
		{"before 1970", -1e9, false},
		{"NaN", math.NaN(), false},
		{"+Inf", math.Inf(1), false},
		{"-Inf", math.Inf(-1), false},
		{"beyond int64 seconds", 1e19, false},
	}
	for _, c := range cases {
		if got := sampleFresh(c.seconds, now, 3*time.Minute); got != c.want {
			t.Errorf("%s (%v): got %v, want %v", c.name, c.seconds, got, c.want)
		}
	}
}

func newTestCollector(q Querier, index *nodeIndex, now time.Time) *collector {
	return &collector{
		query: q, endpoint: Endpoint{Kind: KindPrometheus, Namespace: "monitoring", Service: "prometheus-operated"},
		rateWindow: "300s", staleAfter: 3 * time.Minute, now: func() time.Time { return now }, nodes: index,
	}
}

// TestCollect_CAdvisorFirst: the plain charts keep the cAdvisor root cgroup;
// it is used, node_exporter is not queried for CPU and memory.
func TestCollect_CAdvisorFirst(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q := newFakeQuerier()
	q.answer("", "container_cpu_usage_seconds_total", sample(0.45, "instance", "node-a"))
	q.answer("", `sum by (node, instance) (container_memory_working_set_bytes`, sample(4e9, "instance", "node-a"))
	q.answer("", "timestamp(container_memory", sample(float64(now.Unix()-10), "instance", "node-a"))
	q.answer("", "node_filesystem_size_bytes",
		sample(800e9, "node", "node-a", "mountpoint", "/"),
		sample(500e9, "node", "node-a", "mountpoint", "/var/lib/kubelet"))
	q.answer("", "node_filesystem_avail_bytes{",
		sample(100e9, "node", "node-a", "mountpoint", "/"),
		sample(200e9, "node", "node-a", "mountpoint", "/var/lib/kubelet"))
	q.answer("", "timestamp(node_filesystem_avail_bytes", sample(float64(now.Unix()-10), "node", "node-a"))
	result, _, err := newTestCollector(q, newTestIndex([]string{"node-a"}, nil), now).collect(context.Background(), FamilyNone)
	if err != nil {
		t.Fatal(err)
	}
	node := result.Nodes["node-a"]
	if result.CPUMemoryFamily != FamilyCAdvisor || !node.HasCPUMemory || node.CPUNanoCores != 450_000_000 || node.MemoryBytes != 4e9 {
		t.Fatalf("cpu/memory: family %q, node %+v", result.CPUMemoryFamily, node)
	}
	if !node.HasFS || node.FSCapacityBytes != 500e9 || node.FSUsedBytes != 300e9 {
		t.Fatalf("disk must come from /var/lib/kubelet: %+v", node)
	}
}

// TestCollect_NodeExporterAndIndexRebuild: kube-prometheus-stack drops the
// cAdvisor root and gives node_exporter only IP:9100; nodes resolve through
// node_uname_info, or through the node addresses — rebuilt when a node was
// added after the index was built.
func TestCollect_NodeExporterAndIndexRebuild(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q := newFakeQuerier()
	q.answer("", "node_cpu_seconds_total",
		sample(1.5, "instance", "10.0.0.1:9100"), sample(0.5, "instance", "10.0.0.2:9100"))
	q.answer("", "node_memory_MemTotal_bytes",
		sample(2e9, "instance", "10.0.0.1:9100"), sample(1e9, "instance", "10.0.0.2:9100"))
	q.answer("", "node_uname_info", sample(1, "instance", "10.0.0.1:9100", "nodename", "node-a"))
	cluster := &fakeCluster{nodeNames: []string{"node-a"}, addresses: map[string]string{"10.0.0.2": "node-b"}}
	c := newTestCollector(q, newTestIndex([]string{"node-a"}, nil), now) // built before node-b joined
	c.reloadNodes = cluster.Nodes
	result, index, err := c.collect(context.Background(), FamilyNone)
	if err != nil {
		t.Fatal(err)
	}
	if result.CPUMemoryFamily != FamilyNodeExporter || !result.Nodes["node-a"].HasCPUMemory || !result.Nodes["node-b"].HasCPUMemory {
		t.Fatalf("family %q nodes %+v", result.CPUMemoryFamily, result.Nodes)
	}
	if result.Nodes["node-b"].CPUNanoCores != 500_000_000 || !index.names["node-b"] || cluster.nodeCalls.Load() != 1 {
		t.Fatalf("node-b %+v, index %+v, rebuilds %d", result.Nodes["node-b"], index, cluster.nodeCalls.Load())
	}
}

// TestCollect_OtherClusterIsDropped: a store that also holds
// another cluster gives nothing of it — no nodes, no claims.
func TestCollect_OtherClusterIsDropped(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q := newFakeQuerier()
	q.answer("", "container_cpu_usage_seconds_total", sample(1, "instance", "node-a"), sample(9, "instance", "foreign-1"))
	q.answer("", `sum by (node, instance) (container_memory_working_set_bytes`, sample(1, "instance", "node-a"), sample(9, "instance", "foreign-1"))
	q.answer("", "kubelet_node_name", sample(1, "node", "foreign-1"))
	q.answer("", "kubelet_volume_stats_used_bytes",
		sample(5, "node", "node-a", "namespace", "team-a", "persistentvolumeclaim", "ours"),
		sample(5, "node", "foreign-1", "namespace", "team-a", "persistentvolumeclaim", "theirs"))
	q.answer("", "kubelet_volume_stats_capacity_bytes",
		sample(10, "node", "node-a", "namespace", "team-a", "persistentvolumeclaim", "ours"),
		sample(10, "node", "foreign-1", "namespace", "team-a", "persistentvolumeclaim", "theirs"))
	result, _, err := newTestCollector(q, newTestIndex([]string{"node-a"}, nil), now).collect(context.Background(), FamilyNone)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Nodes) != 1 || !result.Nodes["node-a"].HasCPUMemory {
		t.Fatalf("only this cluster's node: %+v", result.Nodes)
	}
	if len(result.PVCs) != 1 || result.PVCs[0].Name != "ours" {
		t.Fatalf("only claims on this cluster's nodes: %+v", result.PVCs)
	}
	if result.PVCFamily {
		t.Fatal("kubelets of another cluster do not make this cluster's PVC family")
	}
}

// TestCollect_ForeignKubeletsAndUnresolvedClaims: a kubelet outside this
// cluster is counted (the store holds another cluster); volume
// series that resolve to no node of this cluster drop the PVC family, so the
// client does not take "no PVCs" from the store.
func TestCollect_ForeignKubeletsAndUnresolvedClaims(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q := newFakeQuerier()
	q.answer("", "kubelet_node_name", sample(1, "node", "node-a"), sample(1, "node", "worker-of-other-cluster"))
	q.answer("", "kubelet_volume_stats_used_bytes", sample(5, "namespace", "a", "persistentvolumeclaim", "c"))
	q.answer("", "kubelet_volume_stats_capacity_bytes", sample(10, "namespace", "a", "persistentvolumeclaim", "c"))
	result, _, err := newTestCollector(q, newTestIndex([]string{"node-a"}, nil), now).collect(context.Background(), FamilyNone)
	if err != nil {
		t.Fatal(err)
	}
	if result.foreignKubelets != 1 {
		t.Fatalf("foreign kubelets: %d", result.foreignKubelets)
	}
	if result.PVCFamily || len(result.PVCs) != 0 {
		t.Fatalf("unresolved volume series must drop the family: %v %+v", result.PVCFamily, result.PVCs)
	}
}

// TestCollect_FutileRebuildIsReported: a rebuild that still
// leaves misses is reported, so the next rebuilds wait.
func TestCollect_FutileRebuildIsReported(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q := newFakeQuerier()
	q.answer("", "container_cpu_usage_seconds_total", sample(1, "instance", "node-a"), sample(1, "instance", "vm-outside"))
	q.answer("", `sum by (node, instance) (container_memory_working_set_bytes`, sample(1, "instance", "node-a"), sample(1, "instance", "vm-outside"))
	cluster := &fakeCluster{nodeNames: []string{"node-a"}}
	futile := false
	c := newTestCollector(q, newTestIndex([]string{"node-a"}, nil), now)
	c.reloadNodes, c.onFutileRebuild = cluster.Nodes, func() { futile = true }
	if _, _, err := c.collect(context.Background(), FamilyNone); err != nil {
		t.Fatal(err)
	}
	if !futile || cluster.nodeCalls.Load() != 1 {
		t.Fatalf("futile %v, rebuilds %d", futile, cluster.nodeCalls.Load())
	}
}

// TestCollect_PVCFamilyWithoutClaims: a cluster without PVCs still
// has the family when the store scrapes its kubelets.
func TestCollect_PVCFamilyWithoutClaims(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q := newFakeQuerier()
	q.answer("", "kubelet_node_name", sample(1, "node", "node-a"))
	result, _, err := newTestCollector(q, newTestIndex([]string{"node-a"}, nil), now).collect(context.Background(), FamilyNone)
	if err != nil {
		t.Fatal(err)
	}
	if !result.PVCFamily || len(result.PVCs) != 0 {
		t.Fatalf("family %v claims %+v", result.PVCFamily, result.PVCs)
	}
}

// TestCollect_StaleNodeIsNotCovered: a node whose newest sample is older than
// StaleAfter is left to kubelet.
func TestCollect_StaleNodeIsNotCovered(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	q := newFakeQuerier()
	q.answer("", "container_cpu_usage_seconds_total", sample(1, "instance", "fresh"), sample(1, "instance", "stale"))
	q.answer("", `sum by (node, instance) (container_memory_working_set_bytes`, sample(1, "instance", "fresh"), sample(1, "instance", "stale"))
	q.answer("", "timestamp(container_memory",
		sample(float64(now.Unix()-30), "instance", "fresh"), sample(float64(now.Unix()-600), "instance", "stale"))
	result, _, err := newTestCollector(q, newTestIndex([]string{"fresh", "stale"}, nil), now).collect(context.Background(), FamilyNone)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Nodes["fresh"].HasCPUMemory || result.Nodes["stale"].HasCPUMemory {
		t.Fatalf("nodes %+v", result.Nodes)
	}
	// Its history stays reachable.
	if result.nodeMatchers["stale"].cpuMem != `instance="stale"` {
		t.Fatalf("a stale node keeps its matcher: %+v", result.nodeMatchers)
	}
}

func TestCarryMatchers(t *testing.T) {
	result := &Result{CPUMemoryFamily: FamilyCAdvisor, nodeMatchers: map[string]nodeMatcher{"a": {cpuMem: `node="a"`}}}
	previous := map[string]nodeMatcher{
		"a":    {cpuMem: `instance="old"`, fs: `instance="a:9100"`, mount: "/"}, // CPU seen again, disk gone quiet
		"b":    {cpuMem: `node="b"`},                                            // gone quiet, still a node: carried
		"gone": {cpuMem: `node="gone"`},                                         // not a node any more: dropped
	}
	carryMatchers(result, previous, FamilyCAdvisor, newTestIndex([]string{"a", "b"}, nil))
	want := map[string]nodeMatcher{
		"a": {cpuMem: `node="a"`, fs: `instance="a:9100"`, mount: "/"},
		"b": {cpuMem: `node="b"`},
	}
	if len(result.nodeMatchers) != 2 || result.nodeMatchers["a"] != want["a"] || result.nodeMatchers["b"] != want["b"] {
		t.Fatalf("got %+v", result.nodeMatchers)
	}

	// Another CPU / memory family: its old matchers would select nothing.
	other := &Result{CPUMemoryFamily: FamilyNodeExporter, nodeMatchers: map[string]nodeMatcher{}}
	carryMatchers(other, previous, FamilyCAdvisor, newTestIndex([]string{"a", "b"}, nil))
	if other.nodeMatchers["b"].cpuMem != "" || other.nodeMatchers["a"].fs == "" {
		t.Fatalf("CPU carried only within its family, disk always: %+v", other.nodeMatchers)
	}
}

// TestPVCUsage_ExportedNamespaceAndDuplicates: k3s serves volume stats twice
// (max by claim); a renamed namespace is read from exported_namespace, never
// from the scrape's namespace.
func TestPVCUsage_ExportedNamespaceAndDuplicates(t *testing.T) {
	resolver := newNodeResolver(nil, newTestIndex([]string{"node-a"}, map[string]string{"10.0.0.1": "node-a"}))
	used := []Sample{
		sample(20e6, "node", "node-a", "namespace", "metrics663", "persistentvolumeclaim", "data"),
		sample(21e6, "instance", "10.0.0.1:6443", "namespace", "metrics663", "persistentvolumeclaim", "data"), // the k3s duplicate
		sample(5e6, "node", "node-a", "namespace", "default", "exported_namespace", "team-a", "persistentvolumeclaim", "db"),
		sample(1, "node", "node-a", "persistentvolumeclaim", "orphan"),
	}
	capacity := []Sample{
		sample(100e6, "node", "node-a", "namespace", "metrics663", "persistentvolumeclaim", "data"),
		sample(50e6, "node", "node-a", "namespace", "default", "exported_namespace", "team-a", "persistentvolumeclaim", "db"),
	}
	claims := pvcUsage(used, capacity, resolver)
	byKey := map[string]PVCUsage{}
	for _, claim := range claims {
		byKey[claim.Namespace+"/"+claim.Name] = claim
	}
	if len(claims) != 2 || byKey["metrics663/data"].UsedBytes != 21e6 || byKey["team-a/db"].CapacityBytes != 50e6 {
		t.Fatalf("claims %+v", claims)
	}
	if _, leaked := byKey["default/db"]; leaked {
		t.Fatal("a claim must not be filed under the scrape's namespace")
	}
}

func TestCollect_QueryFailureFails(t *testing.T) {
	q := newFakeQuerier()
	q.fail("prometheus-operated", &QueryError{Reason: ReasonForbidden, Code: 403})
	if _, _, err := newTestCollector(q, nil, time.Now()).collect(context.Background(), FamilyNone); err == nil {
		t.Fatal("a refused query must fail the collection")
	}
}

func TestPromDuration(t *testing.T) {
	if promDuration(5*time.Minute) != "300s" || promDuration(time.Millisecond) != "1s" {
		t.Fatal(promDuration(5*time.Minute), promDuration(time.Millisecond))
	}
}

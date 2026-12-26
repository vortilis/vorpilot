// history_test.go — the usage history: its window, query shapes,
// the assembly of answers (gaps, restarts, forecast), and the store side —
// the known store used without collecting, one flight per step, "too large"
// apart from "unreachable", markStale and its pacing, the busy bound, and
// nothing published across an Invalidate.
package metricsstore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/identity"
)

func TestNewHistoryWindow(t *testing.T) {
	cfg := config.DefaultLifecycleConfig().MetricsStore
	now := time.Unix(1_800_000_007, 0)
	cases := []struct {
		window     time.Duration
		step       time.Duration
		rate, peak string
	}{
		{time.Hour, 30 * time.Second, "300s", "75s"},
		{6 * time.Hour, 3 * time.Minute, "300s", "180s"},
		{24 * time.Hour, 12 * time.Minute, "720s", "720s"},
		{7 * 24 * time.Hour, 84 * time.Minute, "5040s", "5040s"},
	}
	for _, c := range cases {
		w := newHistoryWindow(c.window, now, cfg)
		if w.r.Step != c.step || w.points != 120 || w.rateWindow != c.rate || w.peakWindow != c.peak {
			t.Errorf("%s: step %s points %d rate %s peak %s", c.window, w.r.Step, w.points, w.rateWindow, w.peakWindow)
		}
		if w.r.End.Unix()%int64(c.step/time.Second) != 0 || w.r.End.After(now) {
			t.Errorf("%s: end %v not aligned to the step", c.window, w.r.End)
		}
		if got := w.r.End.Sub(w.r.Start); got != time.Duration(w.points-1)*w.r.Step {
			t.Errorf("%s: range %s", c.window, got)
		}
	}
}

func TestPodQueries_ShapeAndEscaping(t *testing.T) {
	w := newHistoryWindow(time.Hour, time.Unix(1_800_000_000, 0), config.DefaultLifecycleConfig().MetricsStore)
	queries := podQueries("prod", controllerPods("api.v2"), w)
	cpu := queries[0].expr
	for _, want := range []string{
		`exported_namespace="prod"`, `namespace="prod",exported_namespace=""`,
		`pod=~"api\\.v2-[bcdfghjklmnpqrstvwxz2456789]{5}"`, `container!="POD"`,
		`sum(max by (pod, container) (increase(`, `[300s]) / 300`,
	} {
		if !strings.Contains(cpu, want) {
			t.Errorf("cpu query lacks %q:\n%s", want, cpu)
		}
	}
	if !strings.Contains(queries[1].expr, "max_over_time(") || !queries[0].main || !queries[1].main || queries[2].main {
		t.Error("memory is a peak; cpu and memory are the main queries, KSM is not")
	}
	if requests := queries[2].expr; !strings.Contains(requests, `phase=~"Pending|Running"`) ||
		!strings.Contains(requests, `restart_policy="Always"`) || !strings.Contains(requests, "sum by (resource)") {
		t.Errorf("requests query: %s", requests)
	}
}

// TestPodQueries_PodCgroupOnlyWithoutContainers: a gVisor pod has only its pod
// and pause cgroups. The fallback is decided per pod and is never
// added to a pod's containers.
func TestPodQueries_PodCgroupOnlyWithoutContainers(t *testing.T) {
	w := newHistoryWindow(time.Hour, time.Unix(1_800_000_000, 0), config.DefaultLifecycleConfig().MetricsStore)
	for name, queries := range map[string][]historyQuery{
		"pod": podQueries("prod", exactPod("api-0"), w), "namespace": podQueries("prod", "", w),
	} {
		for _, expr := range []string{queries[0].expr, queries[1].lighter} {
			parts := strings.Split(expr, " unless on (pod) ")
			if len(parts) != 2 {
				t.Fatalf("%s: the pod cgroup must give way to the pod's containers: %s", name, expr)
			}
			if !strings.Contains(parts[0], `max by (pod) (`) || !strings.Contains(parts[0], `container="",image=""`) {
				t.Errorf("%s: the pod cgroup without the pause one: %s", name, parts[0])
			}
			if !strings.Contains(parts[1], `max by (pod, container) (`) || !strings.Contains(parts[1], `container!="POD"`) {
				t.Errorf("%s: unless needs the container series: %s", name, parts[1])
			}
		}
		if selector := queries[0].expr; name == "namespace" && !strings.Contains(selector, `pod!="",container="",image=""`) {
			t.Errorf("a namespace has no pod filter: only series of pods count: %s", selector)
		}
	}
}

func TestPodQueries_NamespaceHasNoPodFilter(t *testing.T) {
	w := newHistoryWindow(time.Hour, time.Unix(1_800_000_000, 0), config.DefaultLifecycleConfig().MetricsStore)
	queries := podQueries("team-a", "", w)
	if len(queries) != 4 {
		t.Fatalf("a namespace: CPU, memory, requests, limits — no restart marks, got %d queries", len(queries))
	}
	for _, q := range queries {
		if !strings.Contains(q.expr, `exported_pod=""`) {
			t.Fatalf("a KSM with a renamed pod label must not pass for the namespace: %s", q.expr)
		}
		if strings.Contains(q.expr, "pod=~") || strings.Contains(q.expr, ",}") || strings.Contains(q.expr, "{,") {
			t.Fatalf("a namespace query selects by namespace only: %s", q.expr)
		}
		if !strings.Contains(q.expr, `exported_namespace="team-a"`) {
			t.Fatalf("both labelings: %s", q.expr)
		}
	}
}

func TestSumNodes(t *testing.T) {
	start := time.Unix(1000, 0)
	w := historyWindow{r: Range{Start: start, End: start.Add(30 * time.Second), Step: 15 * time.Second}, points: 3}
	series := func(labels map[string]string, points ...Point) RangeSeries {
		return RangeSeries{Labels: labels, Points: points}
	}
	everywhere := []Point{{1000, 1}, {1015, 1}, {1030, 1}}
	uname := []RangeSeries{series(labelsOf("instance", "10.0.0.2:9100", "nodename", "b"), everywhere...)}
	nodeOf := clusterNodeOf(&historyAnswers{uname: uname}, newTestIndex([]string{"a", "b"}, nil), w)
	got := sumNodes([]RangeSeries{
		series(map[string]string{"node": "a"}, Point{1000, 1}, Point{1015, 1}, Point{1030, 1}),
		series(map[string]string{"node": "a", "instance": "dup"}, Point{1000, 3}), // a scraped twice: the larger counts
		series(map[string]string{"instance": "10.0.0.2:9100"}, Point{1015, 2}),    // b by node_uname_info
		series(map[string]string{"instance": "outsider:9100"}, Point{1000, 100}),  // a host outside the cluster
	}, nodeOf, w)
	if got[0] != 3 || got[1] != 3 || got[2] != 1 {
		t.Fatalf("got %v, want [3 3 1]", got)
	}
	if empty := sumNodes(nil, nodeOf, w); !math.IsNaN(empty[0]) {
		t.Fatal("no node, no value")
	}
	// Without an index, a bare host could be anyone's: only `node`-labelled
	// series count, whatever kube-state-metrics knows.
	noIndex := clusterNodeOf(&historyAnswers{
		uname:    []RangeSeries{series(labelsOf("instance", "10.0.0.1:9100", "nodename", "b"), everywhere...)},
		nodeInfo: []RangeSeries{series(labelsOf("node", "b", "internal_ip", "10.0.0.1"), everywhere...)},
	}, nil, w)
	got = sumNodes([]RangeSeries{
		series(map[string]string{"node": "a"}, Point{1000, 1}),
		series(map[string]string{"instance": "10.0.0.1:9100"}, Point{1000, 5}),
	}, noIndex, w)
	if got[0] != 1 {
		t.Fatalf("without an index: got %v, want 1", got[0])
	}
}

// TestNodeExporterCPU_ANodeThatHasJustJoined: the idle time is divided by the
// part of the window the host was there, whole where the store has no clock.
func TestNodeExporterCPU_ANodeThatHasJustJoined(t *testing.T) {
	const cores = `count by (node, instance) (node_cpu_seconds_total{mode="idle"})`
	want := cores + ` - sum by (node, instance) (rate(node_cpu_seconds_total{mode="idle"}[300s]))` +
		` / (clamp_max(max by (node, instance) (rate(node_time_seconds[300s])), 1) or clamp_max(` + cores + `, 1))`
	if got := fmt.Sprintf(nodeExporterCPU, "300s"); got != want {
		t.Fatalf("got %s", got)
	}
	w := newHistoryWindow(24*time.Hour, time.Unix(1_800_000_000, 0), config.DefaultLifecycleConfig().MetricsStore)
	queries := clusterQueries(FamilyNodeExporter, w)
	// A node may live shorter than a step: looked for within it.
	if !slices.ContainsFunc(queries, func(q historyQuery) bool {
		return strings.Contains(q.expr, `(last_over_time(kube_node_info[720s]))`)
	}) {
		t.Fatalf("got %+v", queries)
	}
}

// TestSumNodes_NodesThatAreGone: the cluster's history keeps the nodes it had,
// and still leaves out hosts that never were its nodes.
func TestSumNodes_NodesThatAreGone(t *testing.T) {
	w := groupWindow()
	uname := []RangeSeries{
		onPoints(0, 4, 1, "instance", "10.0.0.5:9100", "nodename", "gone"),
		onPoints(5, 9, 1, "instance", "10.0.0.5:9100", "nodename", "new"), // the address changed hands
		onPoints(0, 3, 1, "instance", "10.0.0.6:9100", "nodename", "gone-too"),
		onPoints(0, 9, 1, "instance", "10.9.9.9:9100", "nodename", "a-vm-outside"),
	}
	info := []RangeSeries{
		onPoints(0, 6, 1, "node", "gone", "internal_ip", "10.0.0.5"), // within the rate window, so past its end
		onPoints(5, 9, 1, "node", "new", "internal_ip", "10.0.0.5"),
		onPoints(0, 5, 1, "node", "gone-too", "internal_ip", "10.0.0.6"),
	}
	cpu := []RangeSeries{
		onPoints(0, 9, 2, "instance", "10.0.0.5:9100"), onPoints(0, 4, 3, "instance", "10.0.0.6:9100"),
		onPoints(0, 9, 100, "instance", "10.9.9.9:9100"),
	}
	index := newTestIndex([]string{"new"}, map[string]string{"10.0.0.5": "new"})
	sum := func(info []RangeSeries) string {
		return row(sumNodes(cpu, clusterNodeOf(&historyAnswers{uname: uname, nodeInfo: info}, index, w), w))
	}
	if got := sum(info); got != "5555522222" {
		t.Errorf("got %s", got)
	}
	// Without kube-state-metrics nothing says which of the gone hosts were nodes.
	if got := sum(nil); got != "-----22222" {
		t.Errorf("without kube-state-metrics: %s", got)
	}
}

// TestHistory_ClusterFromNodeExporter: the whole way from the queries, and a
// failed kube-state-metrics makes the history partial, not wrong.
func TestHistory_ClusterFromNodeExporter(t *testing.T) {
	f := newStoreFixture(t, nil)
	f.query.answer("prometheus-operated", "container_cpu_usage_seconds_total")
	f.query.answer("prometheus-operated", "node_cpu_seconds_total", sample(1, "node", "node-a"))
	f.query.answer("prometheus-operated", "node_memory_MemTotal_bytes", sample(1, "node", "node-a"))
	if got := f.store.Get(context.Background(), "c1"); got.CPUMemoryFamily != FamilyNodeExporter {
		t.Fatalf("setup: %+v", got)
	}
	w := newHistoryWindow(time.Hour, f.clock.Now(), f.store.opts.Config)
	first, last := float64(w.r.Start.Unix()), float64(w.r.End.Unix())
	f.query.answerRange("node_cpu_seconds_total",
		RangeSeries{Labels: labelsOf("node", "node-a"), Points: []Point{{first, 1}, {last, 1}}},
		RangeSeries{Labels: labelsOf("node", "node-gone"), Points: []Point{{first, 2}}})
	f.query.answerRange("kube_node_info", RangeSeries{Labels: labelsOf("node", "node-gone", "internal_ip", "10.0.0.9"), Points: []Point{{first, 1}}})
	cpu := func() (values []float64, partial bool) {
		history, err := f.store.History(context.Background(), "c1", HistoryRequest{Target: Target{Kind: TargetCluster}, Window: time.Hour})
		if err != nil || !hasMetric(history, MetricCPU) {
			t.Fatalf("got %+v, %v", history, err)
		}
		return history.Series[0].Values, history.Partial
	}
	if values, partial := cpu(); values[0] != 3 || lastOf(values) != 1 || partial {
		t.Fatalf("first %v, last %v, partial %v", values[0], lastOf(values), partial)
	}
	f.clock.advance(podStep(f))
	f.query.failRange("kube_node_info", &QueryError{Reason: ReasonError, Code: 500, FromStore: true})
	if _, partial := cpu(); !partial {
		t.Fatal("the nodes that are gone are missing: that must be said")
	}
}

func TestClusterQueries_OnlyScrapedNodesHavePeaks(t *testing.T) {
	w := newHistoryWindow(time.Hour, time.Unix(1_800_000_000, 0), config.DefaultLifecycleConfig().MetricsStore)
	memory := clusterQueries(FamilyCAdvisor, w)[1].expr
	const x = `container_memory_working_set_bytes{id="/",node=""}`
	if want := `(max_over_time(` + x + `[75s]) and on (job, instance, node) (up or (` + x + ` unless on (job) (` + x +
		` and on (job, instance, node) up))))`; !strings.Contains(memory, want) {
		t.Fatalf("lacks %s:\n%s", want, memory)
	}
}

func TestHistory_Cluster(t *testing.T) {
	f := historyFixture(t, nil)
	f.query.answerRange("container_cpu_usage_seconds_total{id=\"/\",", RangeSeries{Points: []Point{{T: 0, V: 2}}})
	f.query.answerRange("container_memory_working_set_bytes{id=\"/\",", RangeSeries{Points: []Point{{T: 0, V: 2}}})
	f.query.answerRange("kube_pod_container_resource_requests",
		RangeSeries{Labels: map[string]string{"resource": "cpu"}, Points: []Point{{T: 0, V: 1}}})
	history, err := f.store.History(context.Background(), "c1", HistoryRequest{Target: Target{Kind: TargetCluster}, Window: time.Hour})
	if err != nil || history.Status != StatusStore || !hasMetric(history, MetricCPU) || !hasMetric(history, MetricMemory) ||
		history.RequestsSource != RequestsHistory || !hasMetric(history, MetricCPURequests) {
		t.Fatalf("got %+v, %v", history, err)
	}
	exprs := strings.Join(f.query.exprs(), "\n")
	// cAdvisor: summed by the store, one series whatever the cluster's size.
	if !strings.Contains(exprs, `sum(max by (node) (increase(container_cpu_usage_seconds_total{id="/",node!=""}`) ||
		!strings.Contains(exprs, `label_replace(increase(container_cpu_usage_seconds_total{id="/",node=""}`) ||
		!strings.Contains(exprs, `exported_pod=""`) || !strings.Contains(exprs, `restart_policy="Always"`) {
		t.Fatalf("the cluster's queries:\n%s", exprs)
	}
}

func TestHistory_NamespaceCurrentPodsWithoutKSM(t *testing.T) {
	f := historyFixture(t, nil)
	f.cluster.pods = []corev1.Pod{
		*testPod("a", "Running", "100m", "", "", ""),
		*testPod("b", "Succeeded", "4", "", "", ""),
	}
	history, err := f.store.History(context.Background(), "c1",
		HistoryRequest{Target: Target{Kind: TargetNamespace, Namespace: "prod", Name: "prod"}, Window: time.Hour})
	if err != nil || history.RequestsSource != RequestsCurrent || history.Current == nil || history.Current.CPURequests != 0.1 {
		t.Fatalf("got %+v / %+v, %v", history, history.Current, err)
	}
	for _, expr := range f.query.exprs() {
		if strings.Contains(expr, "pod=~") {
			t.Fatalf("a namespace has no pod filter: %s", expr)
		}
	}
}

func TestNodeQueries_PerFamily(t *testing.T) {
	w := newHistoryWindow(time.Hour, time.Unix(1_800_000_000, 0), config.DefaultLifecycleConfig().MetricsStore)
	matcher := nodeMatcher{cpuMem: `node="n1"`, fs: `instance="10.0.0.1:9100"`, mount: "/var/lib/kubelet"}
	cadvisor := nodeQueries(FamilyCAdvisor, matcher, w)
	if len(cadvisor) != 4 || !strings.Contains(cadvisor[0].expr, `{id="/",node="n1"}`) ||
		!strings.Contains(cadvisor[2].expr, `instance="10.0.0.1:9100",mountpoint="/var/lib/kubelet"`) {
		t.Fatalf("cadvisor: %+v", cadvisor)
	}
	exporter := nodeQueries(FamilyNodeExporter, nodeMatcher{cpuMem: `instance="n1"`}, w)
	if len(exporter) != 2 || !strings.Contains(exporter[0].expr, `count(count by (cpu)`) ||
		!strings.Contains(exporter[0].expr, `/ (clamp_max(max(rate(node_time_seconds{instance="n1"}[300s])), 1) or vector(1))`) {
		t.Fatalf("node_exporter: %+v", exporter)
	}
}

func TestValues_GapsAndDuplicates(t *testing.T) {
	start := time.Unix(1000, 0)
	w := historyWindow{r: Range{Start: start, End: start.Add(30 * time.Second), Step: 15 * time.Second}, points: 3}
	got := values([]RangeSeries{
		{Points: []Point{{T: 1000, V: 1}, {T: 1030, V: 3}}},
		{Points: []Point{{T: 1000, V: 2}, {T: 9999, V: 7}}},
	}, w)
	if got[0] != 2 || !math.IsNaN(got[1]) || got[2] != 3 {
		t.Fatalf("got %v, want [2 NaN 3]", got)
	}
}

func TestRestartEvents(t *testing.T) {
	counter := func(pod string, points ...Point) RangeSeries {
		return RangeSeries{Labels: map[string]string{"pod": pod, "container": "app"}, Points: points}
	}
	counters := []RangeSeries{
		counter("a", Point{100, 3}, Point{115, 3}, Point{130, 4}, Point{145, 6}), // base 3, two restarts
		counter("b", Point{130, 5}),                // appeared mid-window: no restart
		counter("c", Point{100, 2}, Point{115, 0}), // reset: no restart
	}
	oom := []RangeSeries{{Labels: map[string]string{"pod": "a", "container": "app"}, Points: []Point{{130, 1}}}}
	events := restartEvents(counters, oom, 10)
	if len(events) != 2 || events[0].At.Unix() != 145 || events[0].OOM || events[1].At.Unix() != 130 || !events[1].OOM {
		t.Fatalf("got %+v", events)
	}
	if capped := restartEvents(counters, oom, 1); len(capped) != 1 || capped[0].At.Unix() != 145 {
		t.Fatalf("the newest are kept: %+v", capped)
	}
}

func TestForecast(t *testing.T) {
	day := 24 * time.Hour
	if in, ok := forecast([]Sample{{Value: -100}}, []Sample{{Value: 8640000}}, 90*day); !ok || in != day {
		t.Fatalf("got %s %v, want a day", in, ok)
	}
	if _, ok := forecast([]Sample{{Value: 5}}, []Sample{{Value: 100}}, 90*day); ok {
		t.Fatal("a claim emptying has no forecast")
	}
	if _, ok := forecast([]Sample{{Value: -1}}, []Sample{{Value: 1e12}}, 90*day); ok {
		t.Fatal("past the horizon there is no forecast")
	}
}

// historyFixture is a store fixture whose cluster has found its store.
func historyFixture(t *testing.T, mutate func(*config.MetricsStoreConfig)) *storeFixture {
	t.Helper()
	f := newStoreFixture(t, mutate)
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusStore {
		t.Fatalf("setup: %+v", got)
	}
	return f
}

func podRequest(name string) HistoryRequest {
	return HistoryRequest{Target: Target{Kind: TargetPod, Namespace: "prod", Name: name, UID: "uid-" + name}, Window: time.Hour}
}

// podStep is the step of podRequest's window under the fixture's config, so
// a test moves on by one step whatever the default number of points.
func podStep(f *storeFixture) time.Duration {
	return newHistoryWindow(time.Hour, f.clock.Now(), f.store.opts.Config).r.Step
}

func TestHistory_UsesKnownStoreWithoutCollecting(t *testing.T) {
	f := historyFixture(t, nil)
	f.query.answerRange("container_cpu_usage_seconds_total", RangeSeries{Points: []Point{{T: 0, V: 1}}})
	instant := f.query.calls.Load()
	f.clock.advance(f.store.opts.Config.CacheTTL * 3) // Cluster Dashboard's result is long expired
	caller := identity.ContextWithIdentity(context.Background(), "alice", []string{"admins"})
	history, err := f.store.History(caller, "c1", podRequest("web-0"))
	if err != nil || history.Status != StatusStore || len(history.Series) != 1 || history.Series[0].Metric != MetricCPU {
		t.Fatalf("got %+v, %v", history, err)
	}
	if f.query.calls.Load() != instant {
		t.Fatal("a history must not collect Cluster Dashboard")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ctx := range f.openCtx {
		if identity.UserFromContext(ctx) != "" {
			t.Fatal("history reads run with the cluster's base identity, never the caller's")
		}
	}
}

func TestHistory_OneFlightPerStep(t *testing.T) {
	f := historyFixture(t, nil)
	f.store.History(context.Background(), "c1", podRequest("web-0"))
	calls := f.query.rangeCalls.Load()
	if _, err := f.store.History(context.Background(), "c1", podRequest("web-0")); err != nil || f.query.rangeCalls.Load() != calls {
		t.Fatal("the same object within one step is served from the cache")
	}
	f.clock.advance(podStep(f))
	f.store.History(context.Background(), "c1", podRequest("web-0"))
	if f.query.rangeCalls.Load() == calls {
		t.Fatal("the next step is a new history")
	}
}

func TestHistory_StoreRefusalIsTooLarge(t *testing.T) {
	f := historyFixture(t, nil)
	f.clock.advance(time.Hour)
	f.query.failRange("container_memory_working_set_bytes", &QueryError{Reason: ReasonUnavailable, Code: 503, FromStore: true, TimedOut: true})
	history, err := f.store.History(context.Background(), "c1", podRequest("web-0"))
	if err != nil || !history.TooLarge || len(history.Series) != 0 {
		t.Fatalf("got %+v, %v", history, err)
	}
	if f.store.entries["c1"].staleMarked {
		t.Fatal("a store that answered is alive: nothing to re-check")
	}
}

func TestHistory_UnreachableMarksStaleAtMostPerBackoff(t *testing.T) {
	f := historyFixture(t, nil)
	unreachable := &QueryError{Reason: ReasonUnavailable, Code: 503, Message: "no endpoints available for service"}
	f.query.failRange("container_cpu_usage_seconds_total", unreachable)

	_, err := f.store.History(context.Background(), "c1", podRequest("web-0"))
	var unavailable *HistoryUnavailableError
	if !errors.As(err, &unavailable) || f.store.entries["c1"].staleMarked {
		t.Fatalf("within RetryBackoffMin of the collection nothing is marked: %v", err)
	}
	f.clock.advance(f.store.opts.Config.RetryBackoffMin)
	if _, err := f.store.History(context.Background(), "c1", podRequest("web-0")); !errors.As(err, &unavailable) {
		t.Fatalf("got %v", err)
	}
	if !f.store.entries["c1"].staleMarked {
		t.Fatal("an unreachable store marks the result stale")
	}
	// Cluster Dashboard keeps its store: the fill collects from the known one
	// (it answers instant queries) and never says "detecting".
	if got := f.store.Get(context.Background(), "c1"); got.Status != StatusStore {
		t.Fatalf("Cluster Dashboard after markStale: %+v", got)
	}
	if f.store.entries["c1"].staleMarked {
		t.Fatal("the next publish clears the mark")
	}
}

func TestHistory_StoreGoneEndsInNone(t *testing.T) {
	f := historyFixture(t, nil)
	f.clock.advance(f.store.opts.Config.RetryBackoffMin)
	f.query.failRange("container_cpu_usage_seconds_total", &QueryError{Reason: ReasonUnavailable, Code: 503})
	f.query.fail("prometheus-operated", &QueryError{Reason: ReasonUnavailable, Code: 503})
	f.store.History(context.Background(), "c1", podRequest("web-0"))
	history, err := f.store.History(context.Background(), "c1", podRequest("web-0"))
	if err != nil || history.Status != StatusNone {
		t.Fatalf("a store gone hides the history: %+v, %v", history, err)
	}
}

func TestHistory_NoneWithoutStore(t *testing.T) {
	f := newStoreFixture(t, nil)
	f.cluster.services = nil
	history, err := f.store.History(context.Background(), "c1", podRequest("web-0"))
	if err != nil || history.Status != StatusNone || history.Reason != ReasonNotFound {
		t.Fatalf("got %+v, %v", history, err)
	}
}

func TestHistory_NodeUsesResolvedMatcher(t *testing.T) {
	f := historyFixture(t, nil)
	f.query.answerRange("container_memory_working_set_bytes", RangeSeries{Points: []Point{{T: 0, V: 1}}})
	history, err := f.store.History(context.Background(), "c1",
		HistoryRequest{Target: Target{Kind: TargetNode, Name: "node-a"}, Window: time.Hour})
	if err != nil || history.Status != StatusStore {
		t.Fatalf("got %+v, %v", history, err)
	}
	exprs := strings.Join(f.query.exprs(), "\n")
	if !strings.Contains(exprs, `{id="/",instance="node-a"}`) {
		t.Fatalf("the node's series are selected as the node gauges resolved them:\n%s", exprs)
	}
	other, _ := f.store.History(context.Background(), "c1",
		HistoryRequest{Target: Target{Kind: TargetNode, Name: "node-z"}, Window: time.Hour})
	if len(other.Series) != 0 {
		t.Fatal("a node the store does not cover has no series")
	}
}

// TestHistory_OldResultRefreshedInTheBackground: a page that only shows
// histories gets new nodes now and then — without waiting for the fill.
func TestHistory_OldResultRefreshedInTheBackground(t *testing.T) {
	f := historyFixture(t, nil)
	opens := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.opens
	}
	before := opens()
	f.store.History(context.Background(), "c1", HistoryRequest{Target: Target{Kind: TargetNode, Name: "node-a"}, Window: time.Hour})
	f.store.History(context.Background(), "c1", HistoryRequest{Target: Target{Kind: TargetNode, Name: "node-a"}, Window: time.Hour})
	afterFresh := opens()
	f.clock.advance(f.store.opts.Config.RedetectInterval)
	f.store.History(context.Background(), "c1", HistoryRequest{Target: Target{Kind: TargetNode, Name: "node-a"}, Window: time.Hour})
	waitFor(t, func() bool {
		f.store.mu.Lock()
		defer f.store.mu.Unlock()
		return f.store.entries["c1"].result.CollectedAt.Equal(f.clock.Now())
	})
	if afterFresh-before != 1 { // one flight (the second call is cached), no fill
		t.Fatalf("a fresh result must not be refilled: %d opens", afterFresh-before)
	}
}

// TestHistory_QuietNodeSurvivesRedetection: a node whose series stopped keeps
// its matcher through collections and through the periodic re-detection of
// the same store.
func TestHistory_QuietNodeSurvivesRedetection(t *testing.T) {
	// An open page keeps the entry alive; here the clock jumps instead.
	f := newStoreFixture(t, func(cfg *config.MetricsStoreConfig) { cfg.IdleTTL = time.Hour })
	f.cluster.nodeNames = []string{"node-a", "node-b"}
	usableAnswers(f.query, "prometheus-operated", "node-a", "node-b")
	f.store.Get(context.Background(), "c1")
	usableAnswers(f.query, "prometheus-operated", "node-a") // node-b goes quiet
	for _, step := range []time.Duration{f.store.opts.Config.CacheTTL, f.store.opts.Config.RedetectInterval} {
		f.clock.advance(step)
		if got := f.store.Get(context.Background(), "c1"); got.Status != StatusStore {
			t.Fatalf("after %s: %+v", step, got)
		}
		f.store.mu.Lock()
		matcher := f.store.entries["c1"].result.nodeMatchers["node-b"]
		f.store.mu.Unlock()
		if matcher.cpuMem != `instance="node-b"` {
			t.Fatalf("after %s the quiet node lost its matcher", step)
		}
	}
}

func TestHistory_RequestsFromKSMOrCurrentPods(t *testing.T) {
	f := historyFixture(t, nil)
	f.query.answerRange("container_cpu_usage_seconds_total", RangeSeries{Points: []Point{{T: 0, V: 1}}})
	pod := testPod("web-0", "Running", "500m", "1Gi", "1", "")
	request := podRequest("web-0")
	request.Target.Pod = pod
	history, _ := f.store.History(context.Background(), "c1", request)
	if history.RequestsSource != RequestsCurrent || history.Current == nil || history.Current.CPURequests != 0.5 ||
		!history.Current.HasCPULimits || history.Current.HasMemLimits {
		t.Fatalf("without KSM: %+v / %+v", history, history.Current)
	}

	f.clock.advance(podStep(f))
	f.query.answerRange("kube_pod_container_resource_requests",
		RangeSeries{Labels: map[string]string{"resource": "cpu"}, Points: []Point{{T: 0, V: 0.5}}})
	history, _ = f.store.History(context.Background(), "c1", request)
	if history.RequestsSource != RequestsHistory || !hasMetric(history, MetricCPURequests) {
		t.Fatalf("with KSM: %+v", history)
	}
}

func hasMetric(h *History, metric Metric) bool {
	for _, s := range h.Series {
		if s.Metric == metric {
			return true
		}
	}
	return false
}

func TestHistory_BusyPastTheClusterBound(t *testing.T) {
	f := historyFixture(t, func(cfg *config.MetricsStoreConfig) {
		cfg.History.MaxConcurrent, cfg.History.MaxWaiting, cfg.History.BusyWait = 1, 1, 50*time.Millisecond
	})
	f.query.block = make(chan struct{})
	defer close(f.query.block)
	go f.store.History(context.Background(), "c1", podRequest("first"))
	waitFor(t, func() bool { return f.query.rangeCalls.Load() > 0 })

	// One flight may wait for the slot, then gives up as busy …
	waited := make(chan error, 1)
	go func() {
		_, err := f.store.History(context.Background(), "c1", podRequest("second"))
		waited <- err
	}()
	waitFor(t, func() bool {
		f.store.history.mu.Lock()
		defer f.store.history.mu.Unlock()
		return f.store.history.slots["c1"].waiting == 1
	})
	// … and with it waiting, another is refused at once.
	started := time.Now()
	if _, err := f.store.History(context.Background(), "c1", podRequest("third")); !errors.Is(err, ErrHistoryBusy) || time.Since(started) > 40*time.Millisecond {
		t.Fatalf("got %v after %s, want an immediate busy", err, time.Since(started))
	}
	if err := <-waited; !errors.Is(err, ErrHistoryBusy) {
		t.Fatalf("the waiting flight: got %v, want busy", err)
	}
}

func TestHistory_CloseDuringFlightPublishesNothing(t *testing.T) {
	f := historyFixture(t, nil)
	f.query.block = make(chan struct{})
	defer close(f.query.block)
	done := make(chan error, 1)
	go func() {
		_, err := f.store.History(context.Background(), "c1", podRequest("web-0"))
		done <- err
	}()
	waitFor(t, func() bool { return f.query.rangeCalls.Load() > 0 })
	f.store.Close()
	if err := <-done; err == nil {
		t.Fatal("a flight cut by Close must not answer with data")
	}
	if n := f.store.history.countCluster("c1"); n != 0 {
		t.Fatalf("Close left %d histories", n)
	}
}

func TestHistory_OtherStoreFailureIsUnavailableWithoutMarkStale(t *testing.T) {
	f := historyFixture(t, nil)
	f.clock.advance(time.Hour)
	f.query.failRange("container_cpu_usage_seconds_total", &QueryError{Reason: ReasonError, Code: 400, FromStore: true})
	_, err := f.store.History(context.Background(), "c1", podRequest("web-0"))
	var unavailable *HistoryUnavailableError
	if !errors.As(err, &unavailable) || f.store.entries["c1"].staleMarked {
		t.Fatalf("got %v; a store that answered is not re-checked", err)
	}
}

func TestHistory_EarlyStore503IsNotTooLarge(t *testing.T) {
	f := historyFixture(t, nil)
	f.query.failRange("container_cpu_usage_seconds_total", &QueryError{Reason: ReasonUnavailable, Code: 503, FromStore: true})
	history, err := f.store.History(context.Background(), "c1", podRequest("web-0"))
	if err == nil || history != nil {
		t.Fatalf("a busy store's 503 is a retry, not too large: %+v", history)
	}
}

func TestHistory_PatternChangeIsAnotherHistory(t *testing.T) {
	f := historyFixture(t, nil)
	now := f.clock.Now()
	f.cluster.replicaSets = []appsv1.ReplicaSet{replicaSet("web-aaa", "rs1", "dep", "1", now)}
	request := HistoryRequest{
		Target: Target{Kind: TargetDeployment, Namespace: "prod", Name: "web", UID: "dep", Selector: "app=web"},
		Window: time.Hour,
	}
	f.store.History(context.Background(), "c1", request)
	calls := f.query.rangeCalls.Load()
	f.clock.advance(f.store.opts.Config.History.PodSetTTL) // the pod set is rebuilt; the end moves too
	f.cluster.replicaSets = append(f.cluster.replicaSets, replicaSet("web-bbb", "rs2", "dep", "2", now))
	f.store.History(context.Background(), "c1", request)
	if f.query.rangeCalls.Load() == calls || !strings.Contains(strings.Join(f.query.exprs(), "\n"), "web-bbb") {
		t.Fatal("a new ReplicaSet must reach the queries")
	}
}

func TestHistory_PodSetNotCachedAcrossInvalidate(t *testing.T) {
	f := historyFixture(t, nil)
	block := make(chan struct{})
	f.cluster.rsBlock = block
	request := HistoryRequest{
		Target: Target{Kind: TargetDeployment, Namespace: "prod", Name: "web", UID: "dep"}, Window: time.Hour,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.store.History(context.Background(), "c1", request)
	}()
	waitFor(t, func() bool { return f.cluster.rsCalls.Load() > 0 })
	f.store.Invalidate("c1")
	close(block)
	<-done
	f.store.history.mu.Lock()
	defer f.store.history.mu.Unlock()
	if f.store.history.podSets.Len() != 0 {
		t.Fatal("a pod set built across an Invalidate must not be cached")
	}
}

// TestHistory_NothingPublishedAcrossInvalidate runs Invalidate, as the
// cluster layer's callback would, while a flight is running (run with -race).
func TestHistory_NothingPublishedAcrossInvalidate(t *testing.T) {
	f := historyFixture(t, nil)
	f.query.block = make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		f.store.History(context.Background(), "c1", podRequest("web-0"))
	}()
	waitFor(t, func() bool { return f.query.rangeCalls.Load() > 0 })
	f.store.Invalidate("c1")
	close(f.query.block)
	wg.Wait()
	if n := f.store.history.countCluster("c1"); n != 0 {
		t.Fatalf("a flight started before Invalidate cached %d histories", n)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

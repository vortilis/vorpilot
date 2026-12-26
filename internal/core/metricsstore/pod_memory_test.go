// pod_memory_test.go — the memory query of pods: its moments and its limits,
// the store's scrape interval behind them, and the lighter query after a
// refusal.
package metricsstore

import (
	"context"
	"strings"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/config"
)

func podMemoryOf(window, interval time.Duration, kind Kind) string {
	w := newHistoryWindow(window, time.Unix(1_800_000_000, 0), config.DefaultLifecycleConfig().MetricsStore).
		forStore(historySource{endpoint: Endpoint{Kind: kind}, scrapeInterval: interval})
	return podQueries("prod", exactPod("api-0"), w)[1].expr
}

func TestPodMemoryQuery_MomentsAndLimits(t *testing.T) {
	const minute = time.Minute
	for _, c := range []struct {
		name             string
		window, interval time.Duration
		moments          string // the windows of the sums and of the largest pod
		age              string
	}{
		{"1h: every step is a moment", time.Hour, 30 * time.Second, "[50s] [75s:30s] [50s]", "50"},
		{"6h", 6 * time.Hour, 30 * time.Second, "[50s] [180s:30s] [180s]", "50"},
		{"24h", 24 * time.Hour, 30 * time.Second, "[60s] [720s:60s] [720s]", "50"},
		{"7d", 7 * 24 * time.Hour, 30 * time.Second, "[420s] [5040s:420s] [5040s]", "50"},
		{"24h, scraped every 2 minutes", 24 * time.Hour, 2 * minute, "[140s] [720s:60s] [720s]", "140"},
		{"1h, an unknown interval: a quarter of the rate window", time.Hour, 0, "[75s] [75s:30s] [75s]", "75"},
	} {
		expr := podMemoryOf(c.window, c.interval, KindPrometheus)
		at := 0
		for _, window := range strings.Fields(c.moments) {
			i := strings.Index(expr[at:], window)
			if i < 0 {
				t.Fatalf("%s: no %s after %d in\n%s", c.name, window, at, expr)
			}
			at += i + len(window)
		}
		if !strings.Contains(expr, `> time() - `+c.age+`)`) {
			t.Errorf("%s: a pod is there with a sample of the last %s s:\n%s", c.name, c.age, expr)
		}
	}
}

// The sums are over the pods that are there, and only the largest pod is not
// asked whether it is.
func TestPodMemoryQuery_SumsOnlyPodsThatAreThere(t *testing.T) {
	expr := podMemoryOf(time.Hour, 30*time.Second, KindPrometheus)
	there := strings.Index(expr, `) and ((max by (pod) (timestamp(`)
	if there < 0 || there > strings.Index(expr, `[75s:30s]`) || strings.Count(expr, "timestamp(") != 2 ||
		!strings.HasPrefix(expr, `max(max_over_time(sum((sum by (pod) `) {
		t.Fatalf("got %s", expr)
	}
}

func TestPodMemoryQuery_Stores(t *testing.T) {
	expr := podMemoryOf(time.Hour, 30*time.Second, KindVictoriaMetrics)
	if !strings.Contains(expr, `max by (pod) (default_rollup(container_memory_working_set_bytes{`) || strings.Contains(expr, "timestamp(") {
		t.Errorf("VictoriaMetrics' timestamp() passes over the end of a series:\n%s", expr)
	}
	for _, kind := range []Kind{KindPrometheus, KindThanos, KindMimir} {
		if expr := podMemoryOf(time.Hour, 30*time.Second, kind); strings.Contains(expr, "default_rollup") {
			t.Errorf("%s has no default_rollup:\n%s", kind, expr)
		}
	}
	// A pod without containers is read from its cgroup, in the sums and in the
	// largest pod alike; with them the cgroup gives way (`or` by pod).
	if n := strings.Count(expr, `container="",image=""`); n != 4 {
		t.Errorf("the pod cgroup in both labelings, twice: %d in\n%s", n, expr)
	}
}

// VictoriaMetrics refuses queries over 16 KiB (-search.maxQueryLen).
func TestPodQueries_FitVictoriaMetrics(t *testing.T) {
	cfg := config.DefaultLifecycleConfig().MetricsStore
	namespace, pattern := strings.Repeat("n", 63), strings.Repeat("p", cfg.History.MaxPatternBytes)
	for _, kind := range []Kind{KindPrometheus, KindVictoriaMetrics} {
		w := newHistoryWindow(7*24*time.Hour, time.Unix(1_800_000_000, 0), cfg).forStore(historySource{endpoint: Endpoint{Kind: kind}})
		for i, q := range podQueries(namespace, pattern, w) {
			if len(q.expr) > 16<<10 || len(q.lighter) > 16<<10 {
				t.Errorf("%s, query %d: %d and %d bytes", kind, i, len(q.expr), len(q.lighter))
			}
		}
	}
}

func TestMeasureScrapeInterval(t *testing.T) {
	query := newFakeQuerier()
	measure := func() time.Duration { return measureScrapeInterval(context.Background(), query, Endpoint{}) }
	if got := measure(); got != 0 {
		t.Fatalf("a store without containers: %s", got)
	}
	// Asked of the containers that were there ten minutes ago and still are:
	// short runs must not pass for rare scrapes.
	query.answer("", `[10m]) and container_memory_working_set_bytes{container!="",container!="POD"} and `+
		`container_memory_working_set_bytes{container!="",container!="POD"} offset 10m)`, sample(31.6))
	if got := measure(); got != 32*time.Second {
		t.Fatalf("got %s", got)
	}
	query.fail("", &QueryError{Reason: ReasonError})
	if got := measure(); got != 0 {
		t.Fatalf("a failure is an unknown interval: %s", got)
	}
}

// TestStore_ScrapeIntervalIsAskedAtDetection: once per detection, and one that
// does not get an answer keeps the one before.
func TestStore_ScrapeIntervalIsAskedAtDetection(t *testing.T) {
	f := newStoreFixture(t, func(cfg *config.MetricsStoreConfig) { cfg.IdleTTL = time.Hour })
	f.query.answer("prometheus-operated", "count_over_time", sample(60))
	age := func() bool {
		if _, err := f.store.History(context.Background(), "c1", podRequest("web-0")); err != nil {
			t.Fatal(err)
		}
		exprs := f.query.exprs()
		return strings.Contains(strings.Join(exprs[len(exprs)-6:], "\n"), "> time() - 80)")
	}
	if !age() {
		t.Fatal("the interval of the detection the history itself waited for")
	}
	f.clock.advance(podStep(f))
	if !age() {
		t.Fatal("the interval of the first detection")
	}
	f.query.answer("prometheus-operated", "count_over_time")
	for _, wait := range []time.Duration{f.store.opts.Config.CacheTTL, f.store.opts.Config.RedetectInterval} {
		f.clock.advance(wait)
		f.store.Get(context.Background(), "c1")
		if !age() {
			t.Fatalf("lost after %s", wait)
		}
	}
}

func TestHistory_ALighterQueryAfterARefusal(t *testing.T) {
	f := historyFixture(t, nil)
	f.query.answerRange("container_memory_working_set_bytes", RangeSeries{Points: []Point{{T: 0, V: 1}}})
	f.query.failRange("label_replace", &QueryError{Reason: ReasonError, Code: 422, FromStore: true})
	history, err := f.store.History(context.Background(), "c1", podRequest("web-0"))
	if err != nil || history.TooLarge || !hasMetric(history, MetricMemory) {
		t.Fatalf("got %+v, %v", history, err)
	}

	// When the lighter one fails as well, the first refusal is the answer: the
	// store is alive and must not be looked for again.
	f.clock.advance(podStep(f))
	f.query.failRange("label_replace", &QueryError{Reason: ReasonUnavailable, Code: 503, FromStore: true, TimedOut: true})
	f.query.failRange("[75s])) or (max by (pod)", context.DeadlineExceeded)
	history, err = f.store.History(context.Background(), "c1", podRequest("web-0"))
	if err != nil || !history.TooLarge || f.store.entries["c1"].staleMarked {
		t.Fatalf("got %+v, %v", history, err)
	}

	// Only a refusal as too heavy: a store that is down is not asked again.
	f.clock.advance(podStep(f))
	f.query.failRange("label_replace", &QueryError{Reason: ReasonUnavailable, Code: 503})
	calls := f.query.rangeCalls.Load()
	if _, err := f.store.History(context.Background(), "c1", podRequest("web-0")); err == nil || f.query.rangeCalls.Load()-calls != 6 {
		t.Fatalf("%d queries, %v", f.query.rangeCalls.Load()-calls, err)
	}
}

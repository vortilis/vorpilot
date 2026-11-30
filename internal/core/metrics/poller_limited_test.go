// poller_limited_test.go — a poller of a Desktop user with permissions
// in part of the namespaces lists pod metrics per namespace, in parallel; a
// namespace that refuses or fails is skipped, and the poll fails only when every
// namespace failed.
package metrics

import (
	"context"
	"errors"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clienttesting "k8s.io/client-go/testing"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"
)

func podMetricsClient(t *testing.T, failing map[string]error) podMetricsListFunc {
	t.Helper()
	client := metricsfake.NewSimpleClientset()
	client.PrependReactor("list", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		namespace := action.GetNamespace()
		if err := failing[namespace]; err != nil {
			return true, nil, err
		}
		return true, &metricsv1beta1.PodMetricsList{Items: []metricsv1beta1.PodMetrics{
			{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "p-" + namespace}},
		}}, nil
	})
	return podMetricsLister(client)
}

func testPoller(t *testing.T) *MetricsPoller {
	t.Helper()
	return &MetricsPoller{config: DefaultPollerConfig("c1"), logger: newTestLogger(t)}
}

func namespacesOf(list *metricsv1beta1.PodMetricsList) []string {
	out := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		out = append(out, item.Namespace)
	}
	sort.Strings(out)
	return out
}

func TestListPodMetricsIn_SkipsRefusedAndFailingNamespaces(t *testing.T) {
	refused := apierrors.NewForbidden(schema.GroupResource{Group: "metrics.k8s.io", Resource: "pods"}, "", errors.New(`User "u" cannot list`))
	client := podMetricsClient(t, map[string]error{
		"team-c": refused,
		"team-d": apierrors.NewTimeoutError("slow", 1),
	})

	list, err := testPoller(t).listPodMetricsIn(context.Background(), client, []string{"team-a", "team-b", "team-c", "team-d"})
	if err != nil {
		t.Fatalf("one refused and one failing namespace must not fail the poll: %v", err)
	}
	if got := namespacesOf(list); len(got) != 2 || got[0] != "team-a" || got[1] != "team-b" {
		t.Fatalf("namespaces = %v, want team-a and team-b", got)
	}
}

func TestListPodMetricsIn_EveryNamespaceFailingFailsThePoll(t *testing.T) {
	down := apierrors.NewServiceUnavailable("metrics-server down")
	client := podMetricsClient(t, map[string]error{"team-a": down, "team-b": down})
	if _, err := testPoller(t).listPodMetricsIn(context.Background(), client, []string{"team-a", "team-b"}); err == nil {
		t.Fatal("an unavailable metrics API in every namespace must fail the poll")
	}
}

func TestListPodMetricsIn_NoNamespacesIsEmpty(t *testing.T) {
	list, err := testPoller(t).listPodMetricsIn(context.Background(), podMetricsClient(t, nil), nil)
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("no namespaces → empty list, got %v (err %v)", list, err)
	}
}

// The namespaces are listed in parallel, bounded by limitedPollConcurrency.
func TestListPodMetricsIn_Parallel(t *testing.T) {
	var inFlight, peak atomic.Int32
	list := func(context.Context, string) (*metricsv1beta1.PodMetricsList, error) {
		now := inFlight.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		inFlight.Add(-1)
		return &metricsv1beta1.PodMetricsList{}, nil
	}
	namespaces := make([]string, 16)
	for i := range namespaces {
		namespaces[i] = "ns-" + string(rune('a'+i))
	}
	if _, err := testPoller(t).listPodMetricsIn(context.Background(), list, namespaces); err != nil {
		t.Fatal(err)
	}
	if got := peak.Load(); got < 2 || got > limitedPollConcurrency {
		t.Fatalf("peak concurrency = %d, want parallel and at most %d", got, limitedPollConcurrency)
	}
}

// Limited mode: a refused node-metrics list is no metrics and is not asked
// again until the refusal TTL ends; allowed node metrics are read;
// outside limited mode a refusal stays an error.
func TestListNodeMetrics_RefusalRememberedInLimitedMode(t *testing.T) {
	poller := testPoller(t)
	var calls atomic.Int32
	refuse := func(context.Context) (*metricsv1beta1.NodeMetricsList, error) {
		calls.Add(1)
		return nil, apierrors.NewForbidden(schema.GroupResource{Group: "metrics.k8s.io", Resource: "nodes"}, "", errors.New(`User "u" cannot list`))
	}
	nodes, err := poller.listNodeMetrics(context.Background(), refuse, true)
	if err != nil || nodes == nil || len(nodes.Items) != 0 {
		t.Fatalf("a refusal in limited mode = (%v, %v), want no metrics and no error", nodes, err)
	}
	if _, err := poller.listNodeMetrics(context.Background(), refuse, true); err != nil || calls.Load() != 1 {
		t.Fatalf("the refusal must be remembered: %d calls, err %v", calls.Load(), err)
	}

	poller.nodeMetricsRefusedUntil.Store(time.Now().Add(-time.Second).UnixNano()) // the TTL ran out
	allowed := func(context.Context) (*metricsv1beta1.NodeMetricsList, error) {
		calls.Add(1)
		return &metricsv1beta1.NodeMetricsList{Items: []metricsv1beta1.NodeMetrics{{ObjectMeta: metav1.ObjectMeta{Name: "n1"}}}}, nil
	}
	nodes, err = poller.listNodeMetrics(context.Background(), allowed, true)
	if err != nil || len(nodes.Items) != 1 || calls.Load() != 2 {
		t.Fatalf("after the TTL node metrics are asked again: %v (err %v, %d calls)", nodes, err, calls.Load())
	}

	if _, err := testPoller(t).listNodeMetrics(context.Background(), refuse, false); err == nil {
		t.Fatal("outside limited mode a refusal is an error")
	}
}

func TestPollerPool_FillsThePodNamespacesProvider(t *testing.T) {
	pool := NewMetricsPollerPool(nil, newTestLogger(t))
	var asked string
	pool.SetPodNamespacesProvider(func(_ context.Context, clusterID string) ([]string, bool, error) {
		asked = clusterID
		return []string{"team-a"}, true, nil
	})
	config := DefaultPollerConfig("c1")
	entry, err := pool.Acquire("c1", nil, config)
	if err != nil {
		t.Fatal(err)
	}
	if config.PodNamespaces != nil {
		t.Fatal("the caller's config must not be mutated")
	}
	namespaces, limited, err := entry.pollerConfig.PodNamespaces(context.Background())
	if err != nil || !limited || len(namespaces) != 1 || asked != "c1" {
		t.Fatalf("provider = %v %v %v asked %q", namespaces, limited, err, asked)
	}
}

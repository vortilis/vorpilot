// detect_test.go — candidate discovery (operator resources, selectors, ports,
// routePrefix) and the ranking of probed candidates.
package metricsstore

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func service(namespace, name string, labels map[string]string, ports ...corev1.ServicePort) corev1.Service {
	return corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: labels},
		Spec:       corev1.ServiceSpec{Ports: ports},
	}
}

func port(name string, number int32) corev1.ServicePort {
	return corev1.ServicePort{Name: name, Port: number}
}

func TestCandidates_SourcesAndOrder(t *testing.T) {
	cluster := &fakeCluster{
		custom: map[string][]customItem{
			"/apis/monitoring.coreos.com/v1/prometheuses": {{Namespace: "monitoring", Name: "kps", RoutePrefix: "/prom/"}},
			"/apis/operator.victoriametrics.com/v1beta1/vmclusters": {
				{Namespace: "vm", Name: "main"},
				{Namespace: "vm", Name: "not-created-yet"}, // its Service does not exist: skipped
			},
		},
		services: map[string][]corev1.Service{
			// kube-prometheus-stack names the governing service's port http-web
			// (older operators: web); the CR candidate takes the Service's own.
			"operated-prometheus=true": {service("monitoring", "prometheus-operated", nil, port("http-web", 9090))},
			"vmselect-by-name":         {service("vm", "vmselect-main", nil, port("http", 8481))},
			"app.kubernetes.io/name in (prometheus,victoria-metrics-single,vmsingle,vmselect,thanos-query)": {
				service("monitoring", "prometheus-server", map[string]string{"app.kubernetes.io/name": "prometheus"}, port("http", 80)),
				service("vm", "vmsingle-x", map[string]string{"app.kubernetes.io/name": "victoria-metrics-single"},
					port("http", 8428), port("grpc", 8429)),
				service("other", "two-unnamed", map[string]string{"app.kubernetes.io/name": "prometheus"},
					corev1.ServicePort{Port: 1}, corev1.ServicePort{Port: 2}),
			},
		},
	}
	endpoints, problems := candidates(context.Background(), cluster, 10)
	if problems != (listProblems{}) {
		t.Fatalf("nothing failed: %+v", problems)
	}
	want := []Endpoint{
		{KindPrometheus, "monitoring", "prometheus-operated", "http", "http-web", "/prom"}, // CR first, keeps routePrefix
		{KindVictoriaMetrics, "vm", "vmselect-main", "http", "http", "/select/0/prometheus"},
		{KindPrometheus, "monitoring", "prometheus-server", "http", "http", ""},
		{KindVictoriaMetrics, "vm", "vmsingle-x", "http", "http", ""},
	}
	if len(endpoints) != len(want) {
		t.Fatalf("got %+v", endpoints)
	}
	for i := range want {
		if endpoints[i] != want[i] {
			t.Errorf("%d: got %+v, want %+v", i, endpoints[i], want[i])
		}
	}
	// The limit applies per group (review n3): one from the operator
	// resources, one from the selectors.
	limited, _ := candidates(context.Background(), cluster, 1)
	if len(limited) != 2 || limited[0].Service != "prometheus-operated" || limited[1].Service != "prometheus-server" {
		t.Fatalf("limit per group: got %+v", limited)
	}
}

func TestCandidates_ListProblemsAreTold(t *testing.T) {
	resource := schema.GroupResource{Resource: "services"}
	_, problems := candidates(context.Background(), &fakeCluster{serviceErr: apierrors.NewForbidden(resource, "", errors.New("rbac"))}, 10)
	if !problems.forbidden || problems.unauthErr != nil || problems.unavailable {
		t.Fatalf("refused: %+v", problems)
	}
	_, problems = candidates(context.Background(), &fakeCluster{serviceErr: apierrors.NewUnauthorized("expired")}, 10)
	if problems.unauthErr == nil {
		t.Fatalf("a 401 of the cluster's own API is the sign-in signal: %+v", problems)
	}
	_, problems = candidates(context.Background(), &fakeCluster{serviceErr: errors.New("tunnel down")}, 10)
	if !problems.unavailable {
		t.Fatalf("an outage: %+v", problems)
	}
	if reason, _ := noCandidateReason(problems); reason != ReasonUnavailable {
		t.Fatalf("an outage is not \"no store\": %s", reason)
	}
}

func usableAnswers(q *fakeQuerier, service string, nodes ...string) {
	var cpu, mem []Sample
	for _, node := range nodes {
		cpu = append(cpu, sample(1, "instance", node))
		mem = append(mem, sample(1e9, "instance", node))
	}
	q.answer(service, "container_cpu_usage_seconds_total", cpu...)
	q.answer(service, `sum by (node, instance) (container_memory_working_set_bytes`, mem...)
}

func testCollectorFactory(q Querier, now time.Time) func(Endpoint, *nodeIndex) *collector {
	return func(endpoint Endpoint, index *nodeIndex) *collector {
		c := newTestCollector(q, index, now)
		c.endpoint = endpoint
		return c
	}
}

// TestDetect_RanksByCoverage: an application Prometheus that covers one node
// loses to the cluster store that covers three.
func TestDetect_RanksByCoverage(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cluster := &fakeCluster{services: map[string][]corev1.Service{
		"app.kubernetes.io/name in (prometheus,victoria-metrics-single,vmsingle,vmselect,thanos-query)": {
			service("apps", "app-prometheus", map[string]string{"app.kubernetes.io/name": "prometheus"}, port("http", 80)),
			service("monitoring", "cluster-prometheus", map[string]string{"app.kubernetes.io/name": "prometheus"}, port("http", 80)),
		},
	}}
	q := newFakeQuerier()
	usableAnswers(q, "app-prometheus", "node-a")
	usableAnswers(q, "cluster-prometheus", "node-a", "node-b", "node-c")
	index := newTestIndex([]string{"node-a", "node-b", "node-c"}, nil)
	found := detect(context.Background(), q, testCollectorFactory(q, now), cluster, 8, index, now)
	if found.result.Status != StatusStore || found.result.Endpoint.Service != "cluster-prometheus" || len(found.result.Nodes) != 3 {
		t.Fatalf("got %+v", found.result)
	}
}

// TestDetect_SeveralClustersAreLeftOut: a store whose series
// name several clusters is not used, even when it would cover more nodes.
func TestDetect_SeveralClustersAreLeftOut(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cluster := &fakeCluster{services: map[string][]corev1.Service{
		"app.kubernetes.io/name in (prometheus,victoria-metrics-single,vmsingle,vmselect,thanos-query)": {
			service("monitoring", "thanos-query", map[string]string{"app.kubernetes.io/name": "thanos-query"}, port("http", 9090)),
			service("monitoring", "local", map[string]string{"app.kubernetes.io/name": "prometheus"}, port("http", 80)),
		},
	}}
	q := newFakeQuerier()
	usableAnswers(q, "thanos-query", "node-a", "node-b")
	q.answer("thanos-query", clusterLabelValues, sample(3))
	usableAnswers(q, "local", "node-a")
	q.answer("local", clusterLabelValues, sample(1))
	found := detect(context.Background(), q, testCollectorFactory(q, now), cluster, 8, nil, now)
	if found.result.Status != StatusStore || found.result.Endpoint.Service != "local" {
		t.Fatalf("got %+v", found.result)
	}
}

func TestDetect_NoneReasons(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	candidate := map[string][]corev1.Service{"operated-prometheus=true": {service("m", "prometheus-operated", nil, port("web", 9090))}}
	cases := []struct {
		name    string
		cluster *fakeCluster
		fail    error
		reason  string
	}{
		{"no candidate", &fakeCluster{}, nil, ReasonNotFound},
		{"no data", &fakeCluster{services: candidate}, nil, ReasonNotFound},
		{"refused", &fakeCluster{services: candidate}, &QueryError{Reason: ReasonForbidden, Code: 403}, ReasonForbidden},
		{"down", &fakeCluster{services: candidate}, &QueryError{Reason: ReasonUnavailable, Code: 503}, ReasonUnavailable},
	}
	for _, c := range cases {
		q := newFakeQuerier()
		if c.fail != nil {
			q.fail("prometheus-operated", c.fail)
		}
		found := detect(context.Background(), q, testCollectorFactory(q, now), c.cluster, 8, nil, now)
		if found.result.Status != StatusNone || found.result.Reason != c.reason {
			t.Errorf("%s: got %+v, want %s", c.name, found.result, c.reason)
		}
	}
}

// TestDetect_ForeignKubeletsAreLeftOut: a store without a
// cluster label that scrapes kubelets of another cluster is left out.
func TestDetect_ForeignKubeletsAreLeftOut(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cluster := &fakeCluster{services: map[string][]corev1.Service{
		"operated-prometheus=true": {service("m", "prometheus-operated", nil, port("web", 9090))},
	}}
	q := newFakeQuerier()
	usableAnswers(q, "prometheus-operated", "node-a")
	q.answer("prometheus-operated", "kubelet_node_name", sample(1, "node", "node-a"), sample(1, "node", "node1"))
	found := detect(context.Background(), q, testCollectorFactory(q, now), cluster, 8, newTestIndex([]string{"node-a"}, nil), now)
	if found.result.Status != StatusNone || !strings.Contains(found.result.Detail, "another cluster") {
		t.Fatalf("got %+v", found.result)
	}
}

// TestDetect_StoreUnauthorizedIsNotTheSignIn: a store's own 401
// (Mimir without a tenant header, basic auth) is a refusal of that store, not
// an expired cluster credential; the cluster API's own 401 is.
func TestDetect_StoreUnauthorizedIsNotTheSignIn(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cluster := &fakeCluster{services: map[string][]corev1.Service{
		"operated-prometheus=true": {service("m", "prometheus-operated", nil, port("web", 9090))},
	}}
	q := newFakeQuerier()
	q.fail("prometheus-operated", classifyQueryError(apierrors.NewUnauthorized("no org id")))
	found := detect(context.Background(), q, testCollectorFactory(q, now), cluster, 8, nil, now)
	if found.unauthErr != nil || found.result.Reason != ReasonForbidden {
		t.Fatalf("a store's 401 must not reach the sign-in state: %+v / %v", found.result, found.unauthErr)
	}
	expired := &fakeCluster{serviceErr: apierrors.NewUnauthorized("token expired")}
	if found := detect(context.Background(), q, testCollectorFactory(q, now), expired, 8, nil, now); found.unauthErr == nil {
		t.Fatal("the cluster API's own 401 is the sign-in signal")
	}
}

func TestQueryPortAndPrefix(t *testing.T) {
	svc := service("m", "s", nil, port("metrics", 8080), port("http-web", 9090))
	if got, ok := queryPort(&svc); !ok || got != "http-web" {
		t.Fatalf("named: %q %v", got, ok)
	}
	single := service("m", "s", nil, corev1.ServicePort{Port: 8428})
	if got, ok := queryPort(&single); !ok || got != "8428" {
		t.Fatalf("single unnamed: %q %v", got, ok)
	}
	for in, want := range map[string]string{"": "", "/": "", "prom": "/prom", "/prom/": "/prom"} {
		if got := normalizePrefix(in); got != want {
			t.Errorf("normalizePrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

// manager_subscribe_remote_test.go pins the remote side of enrichment: for a
// remote cluster (a key the test provider owns) Subscribe starts the
// background enrichers — pod metrics poller, endpoints,
// node/namespace/workload metrics — exactly as for a direct cluster when the
// cluster's own identity may read it, and none of them when it may not or the
// check fails. Direct clusters never ask.
package subscription

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	"vortilis.com/vorpilot/pkg/logger"
)

const testRemoteCluster = "remote-5d1e7a90"

// prefixRemoteProvider stands in for an extension's remote provider: it owns
// remote-* keys and handles every id.
type prefixRemoteProvider struct{}

func (prefixRemoteProvider) OwnsRemoteCluster(clusterID string) bool {
	return strings.HasPrefix(clusterID, "remote-")
}

func (prefixRemoteProvider) ResolveRemoteRestConfig(
	context.Context, string, kubernetes.RemoteRestConfigProfile,
) (*rest.Config, bool, error) {
	return &rest.Config{Host: "https://route.remote.test:443"}, true, nil
}

// newEnricherGateTestManager wires a SubscriptionManager with every enricher
// present. The metrics enrichers get nil aggregator pools, so their Acquire
// succeeds without I/O and the has*Enricher flag records whether it was called.
func newEnricherGateTestManager(t *testing.T, directContext string, withProvider bool) *SubscriptionManager {
	t.Helper()
	lg, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	cm, err := kubernetes.NewClusterManagerWithConfig(&rest.Config{Host: "https://127.0.0.1:1"}, directContext)
	if err != nil {
		t.Fatalf("cluster manager: %v", err)
	}
	if withProvider {
		cm.SetRemoteRestConfigProvider(prefixRemoteProvider{})
	}
	informerPool := informer.NewInformerPool(nil, cm, lg)
	pollerPool := metrics.NewMetricsPollerPool(nil, lg)
	sm := NewSubscriptionManager(informerPool, pollerPool, nil, nil, nil, lg)
	sm.nodeMetricsEnricher = NewNodeMetricsEnricher(sm.ctx, nil, lg)
	sm.namespaceMetricsEnricher = NewNamespaceMetricsEnricher(sm.ctx, nil, informerPool, lg)
	sm.workloadMetricsEnricher = NewWorkloadMetricsEnricher(sm.ctx, nil, lg)
	// An identity that may not read, by default; cases override it.
	setRemoteReadAccess(sm, false, nil)
	t.Cleanup(func() {
		_ = sm.Stop()
		_ = pollerPool.Stop()
		_ = informerPool.Stop(time.Second)
		_ = cm.Stop()
	})
	return sm
}

// setRemoteReadAccess replaces the identity review with a fixed answer and counts
// the reviews made.
func setRemoteReadAccess(sm *SubscriptionManager, allowed bool, err error) *int {
	reviews := new(int)
	sm.remoteEnrichment = newRemoteEnrichmentGate(func(string) (bool, error) {
		*reviews++
		return allowed, err
	}, func() time.Duration { return time.Minute })
	return reviews
}

type enricherAcquisitions struct {
	podPoller, endpoints, nodeMetrics, namespaceMetrics, workloadMetrics bool
	pollers                                                              int
}

// acquireEnrichersFor runs the Subscribe enricher step for one request and
// reports what it acquired. The endpoint enricher is pre-seeded with one
// reference for the namespace, so Acquire takes its refcount-only fast path:
// a second reference proves the call without building endpoint informers.
func acquireEnrichersFor(t *testing.T, sm *SubscriptionManager, cluster, resourceType string) enricherAcquisitions {
	t.Helper()
	const namespace = "default"
	endpointKey := cluster + "/" + namespace
	sm.endpointEnricher.namespaceRefs[endpointKey] = 1

	request := SubscribeRequest{ClusterName: cluster, ResourceType: resourceType, Namespace: namespace}
	sub := sm.newSubscription(request, &MockServerStream{ctx: context.Background()})
	sm.acquireSubscriptionEnrichers(request, sub)

	got := enricherAcquisitions{
		podPoller:        sub.pollerEntry != nil || sub.enricher != nil,
		endpoints:        sub.hasEndpointEnricher || sm.endpointEnricher.namespaceRefs[endpointKey] != 1,
		nodeMetrics:      sub.hasNodeMetricsEnricher,
		namespaceMetrics: sub.hasNamespaceMetricsEnricher,
		workloadMetrics:  sub.hasWorkloadMetricsEnricher,
		pollers:          sm.pollerPool.GetDebugInfo().TotalPollers,
	}
	sm.releaseSubscriptionEnrichers(sub)
	sub.cancel()
	delete(sm.endpointEnricher.namespaceRefs, endpointKey)
	return got
}

// expectedAcquisitions is the pre-S8 enricher map, i.e. what a direct cluster gets.
func expectedAcquisitions(resourceType string) enricherAcquisitions {
	want := enricherAcquisitions{}
	switch resourceType {
	case "pods":
		want.podPoller, want.pollers = true, 1
	case "services":
		want.endpoints = true
	case "nodes":
		want.nodeMetrics = true
	case "namespaces":
		want.namespaceMetrics = true
	case "deployments", "daemonsets", "statefulsets":
		want.workloadMetrics = true
	}
	return want
}

var enrichableTestResourceTypes = []string{
	"pods", "services", "nodes", "namespaces", "deployments", "daemonsets", "statefulsets",
}

func TestAcquireSubscriptionEnrichers_RemoteWithoutReadAccessAcquiresNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{name: "denied"}, {name: "review failed", err: errors.New("tunnel down")}} {
		for _, resourceType := range enrichableTestResourceTypes {
			t.Run(tc.name+"/"+resourceType, func(t *testing.T) {
				sm := newEnricherGateTestManager(t, "direct", true)
				setRemoteReadAccess(sm, false, tc.err)
				if got := acquireEnrichersFor(t, sm, testRemoteCluster, resourceType); got != (enricherAcquisitions{}) {
					t.Fatalf("remote cluster acquired enrichment: %+v", got)
				}
			})
		}
	}
}

// Parity — a remote cluster whose identity may read it gets the
// enrichers a direct cluster gets.
func TestAcquireSubscriptionEnrichers_RemoteWithReadAccessMatchesDirect(t *testing.T) {
	for _, resourceType := range enrichableTestResourceTypes {
		t.Run(resourceType, func(t *testing.T) {
			sm := newEnricherGateTestManager(t, "direct", true)
			setRemoteReadAccess(sm, true, nil)
			got := acquireEnrichersFor(t, sm, testRemoteCluster, resourceType)
			if want := expectedAcquisitions(resourceType); got != want {
				t.Fatalf("enrichers = %+v, want %+v (as a direct cluster)", got, want)
			}
		})
	}
}

func TestAcquireSubscriptionEnrichers_DirectClusterUnchanged(t *testing.T) {
	cases := []struct {
		name, cluster string
		withProvider  bool
	}{
		{name: "direct context with provider", cluster: "direct", withProvider: true},
		{name: "direct context named like a remote key wins", cluster: "remote-direct", withProvider: true},
		{name: "rc key without provider", cluster: testRemoteCluster, withProvider: false},
	}
	for _, tc := range cases {
		for _, resourceType := range enrichableTestResourceTypes {
			t.Run(tc.name+"/"+resourceType, func(t *testing.T) {
				directContext := "direct"
				if tc.cluster == "remote-direct" {
					directContext = tc.cluster
				}
				sm := newEnricherGateTestManager(t, directContext, tc.withProvider)
				got := acquireEnrichersFor(t, sm, tc.cluster, resourceType)
				if want := expectedAcquisitions(resourceType); got != want {
					t.Fatalf("enrichers = %+v, want %+v", got, want)
				}
			})
		}
	}
}

func TestSkipRemoteClusterEnrichers_OnlyEnrichableRemoteSubscriptions(t *testing.T) {
	sm := newEnricherGateTestManager(t, "direct", true)
	reviews := setRemoteReadAccess(sm, false, nil)
	cases := []struct {
		cluster, resourceType string
		want                  bool
	}{
		{cluster: testRemoteCluster, resourceType: "pods", want: true},
		{cluster: testRemoteCluster, resourceType: "configmaps"},
		{cluster: "direct", resourceType: "pods"},
	}
	for _, tc := range cases {
		request := SubscribeRequest{ClusterName: tc.cluster, ResourceType: tc.resourceType}
		if got := sm.skipRemoteClusterEnrichers(request); got != tc.want {
			t.Errorf("skipRemoteClusterEnrichers(%s, %s) = %v, want %v", tc.cluster, tc.resourceType, got, tc.want)
		}
	}
	if *reviews != 1 {
		t.Errorf("reviews = %d, want 1: only the enrichable remote subscription asks", *reviews)
	}

	var nilPool SubscriptionManager
	if nilPool.skipRemoteClusterEnrichers(SubscribeRequest{ClusterName: testRemoteCluster, ResourceType: "pods"}) {
		t.Error("manager without informer pool must not skip")
	}
}

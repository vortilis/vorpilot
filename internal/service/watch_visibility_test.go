// watch_visibility_test.go covers the entry check of WatchResources:
// it runs before the readiness gate, the cell extractor (discovery and the
// CRD printer-column cache) and Subscribe (enrichers, informer), and answers a
// hidden cluster with exactly the status an absent context gets from the real
// Subscribe → InformerPool chain. A refusal never stores a nil extractor in
// the CRD-column cache; a policy not loaded is Unavailable.
package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/runtime/schema"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/core/metrics"
	"vortilis.com/vorpilot/internal/core/printers"
	"vortilis.com/vorpilot/internal/core/subscription"
	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// newVisWatchService wires a WatchService over cm with a real subscription
// manager and informer pool, plus a client pool so the CRD path is live.
func newVisWatchService(t *testing.T, cm *kubernetes.ClusterManager) *WatchService {
	t.Helper()
	log := visLogger(t)
	pool := informer.NewInformerPool(nil, cm, log)
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	sm := subscription.NewSubscriptionManager(pool, metrics.NewMetricsPollerPool(nil, log), nil, nil, nil, log)
	t.Cleanup(func() { _ = sm.Stop() })
	clientPool := kubernetes.NewClientPool(log)
	t.Cleanup(clientPool.Stop)
	ws := NewWatchService(sm, printers.NewRegistry(printers.NewFallbackExtractor(true)), cm, clientPool, 30*time.Second, log)
	t.Cleanup(ws.Stop)
	return ws
}

func watchProd(ws *WatchService, ctx context.Context, cells bool) (error, *MockWatchResourcesServer) {
	stream := &MockWatchResourcesServer{ctx: ctx}
	err := ws.WatchResources(&pbv1.WatchResourcesRequest{
		ClusterId: "prod", ResourceType: "widgets.example.com", IncludeTableCells: cells,
	}, stream)
	return err, stream
}

func crdCacheSize(ws *WatchService) int {
	n := 0
	ws.crdExtractorCache.Range(func(_, _ any) bool { n++; return true })
	return n
}

func TestWatchResources_HiddenClusterAnswersAsAbsent(t *testing.T) {
	hidden, _ := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	hiddenWS := newVisWatchService(t, hidden)
	absentWS := newVisWatchService(t, newVisCM(t, "other"))

	want, _ := watchProd(absentWS, visUserCtx(), false)
	require.Error(t, want)
	require.Equal(t, codes.NotFound, status.Code(want), "natural chain of an absent context: %v", want)

	got, stream := watchProd(hiddenWS, visUserCtx(), true)
	require.Error(t, got)
	assert.Equal(t, status.Code(want), status.Code(got))
	assert.Equal(t, status.Convert(want).Message(), status.Convert(got).Message())
	assert.Empty(t, stream.updates)
	assert.Zero(t, crdCacheSize(hiddenWS), "a refused entry never reaches the CRD-column cache")
	assert.Zero(t, hiddenWS.subscriptionManager.GetSubscriptionCount(), "no subscription, no enrichers")
}

func TestWatchResources_NotLoadedIsUnavailable(t *testing.T) {
	cm, _ := newHiddenCM(t, clusteraccess.OutcomeNotLoaded)
	ws := newVisWatchService(t, cm)
	err, _ := watchProd(ws, visUserCtx(), true)
	assert.Equal(t, codes.Unavailable, status.Code(err), "%v", err)
	assert.Zero(t, crdCacheSize(ws))
}

func TestWatchResources_VisibleAdminSystemReachReadinessGate(t *testing.T) {
	cm, gate := newHiddenCM(t, clusteraccess.OutcomeInvisible)
	ws := newVisWatchService(t, cm)
	for name, ctx := range map[string]context.Context{"admin": visAdminCtx(), "system": context.Background()} {
		err, _ := watchProd(ws, ctx, false)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err), name)
	}
	gate.set("prod", clusteraccess.OutcomeVisible)
	err, _ := watchProd(ws, visUserCtx(), false)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "visible: the readiness gate still applies")
}

// TestGetCRDExtractor_RefusalDoesNotPoisonCache covers a policy change between
// the entry check and the CRD fetch: the refusal must not cache a nil
// extractor that every caller allowed to see the cluster would then inherit.
func TestGetCRDExtractor_RefusalDoesNotPoisonCache(t *testing.T) {
	gvr := schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}

	for _, outcome := range []clusteraccess.Outcome{clusteraccess.OutcomeInvisible, clusteraccess.OutcomeNotLoaded} {
		cm, _ := newHiddenCM(t, outcome)
		ws := newVisWatchService(t, cm)
		assert.Nil(t, ws.getCRDExtractorWithGVR(visUserCtx(), "prod", "widgets.example.com", gvr))
		assert.Zero(t, crdCacheSize(ws), "outcome %d: refusal left a cache entry", outcome)
	}

	// Contrast: a genuinely absent context still caches its miss (unchanged).
	absentWS := newVisWatchService(t, newVisCM(t, "other"))
	assert.Nil(t, absentWS.getCRDExtractorWithGVR(visUserCtx(), "prod", "widgets.example.com", gvr))
	assert.Equal(t, 1, crdCacheSize(absentWS))
}

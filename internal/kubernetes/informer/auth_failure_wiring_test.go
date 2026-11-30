// auth_failure_wiring_test.go exercises request-aware auth classification through
// the production informer builder, including create/revive generation boundaries.
package informer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/rest"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/kubernetes"
)

type informerStatusRoundTripper struct {
	code    int
	reason  metav1.StatusReason
	message string
}

func (rt *informerStatusRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := json.Marshal(&metav1.Status{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
		Status:   metav1.StatusFailure,
		Message:  rt.message,
		Reason:   rt.reason,
		Code:     int32(rt.code),
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: rt.code,
		Status:     http.StatusText(rt.code),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(body))),
		Request:    req,
	}, nil
}

func newProductionAuthPool(t *testing.T, cfg *rest.Config, cluster string) (*InformerPool, *kubernetes.ClusterManager) {
	t.Helper()
	cm, err := kubernetes.NewClusterManagerWithConfig(cfg, cluster)
	if err != nil {
		t.Fatalf("NewClusterManagerWithConfig: %v", err)
	}
	t.Cleanup(func() { _ = cm.Stop() })
	pool := NewInformerPool(nil, cm, poolSeamLogger(t))
	t.Cleanup(func() { _ = pool.Stop(2 * time.Second) })
	return pool, cm
}

func addOpenSibling(pool *InformerPool, cluster, suffix string) *ManagedInformer {
	mi := &ManagedInformer{
		key:         cluster + "/" + suffix,
		clusterName: cluster,
		stopCh:      make(chan struct{}),
		errorState:  &errorState{},
	}
	pool.informers.Store(mi.key, mi)
	return mi
}

func TestProductionInformer_ActualImpersonationWithoutGroupsHashIsRequestLocal(t *testing.T) {
	const cluster = "actual-impersonation"
	forbiddenMessage := "secrets is forbidden for viewer"
	pool, cm := newProductionAuthPool(t, &rest.Config{
		Host:        "https://kubernetes.invalid",
		BearerToken: "base-token",
		Transport: &informerStatusRoundTripper{
			code: http.StatusForbidden, reason: metav1.StatusReasonForbidden, message: forbiddenMessage,
		},
		Impersonate: rest.ImpersonationConfig{Groups: []string{"viewer"}},
	}, cluster)
	cm.RecordProbeResult(cluster, nil)
	before, _ := cm.GetCluster(cluster)

	sibling := addOpenSibling(pool, cluster, "pods/default/base")
	base := addOpenSibling(pool, cluster, "nodes//base")
	mi, err := pool.GetOrCreate(context.Background(), cluster, "secrets", "default")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, mi.IsInError) {
		t.Fatal("initial impersonated Forbidden never entered ordinary informer error state")
	}

	h := newMockErrorAwareHandler()
	if _, err := mi.AddEventHandlerWithRegistration(h); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
	if h.getErrorCount() != 1 {
		t.Fatalf("catch-up OnError count = %d, want 1", h.getErrorCount())
	}
	h.mu.Lock()
	catchUpErr := h.errors[0]
	h.mu.Unlock()
	if !apierrors.IsForbidden(catchUpErr) || !strings.Contains(catchUpErr.Error(), forbiddenMessage) {
		t.Fatalf("catch-up error lost typed/original Forbidden: %v", catchUpErr)
	}

	after, _ := cm.GetCluster(cluster)
	if after.Status != before.Status || after.Reason != before.Reason ||
		after.ErrorMessage != before.ErrorMessage || cm.IsNeedsAuth(cluster) || pool.IsSuspended(cluster) {
		t.Fatalf("request-local Forbidden changed global state: before=%+v after=%+v ownerNeedsAuth=%v suspended=%v",
			before, after, cm.IsNeedsAuth(cluster), pool.IsSuspended(cluster))
	}
	if stopChClosed(sibling) || stopChClosed(base) {
		t.Fatal("request-local Forbidden closed a sibling or base informer stop channel")
	}
}

func TestProductionInformer_BaseCredentialFailureProjectsHealthAndRecovers(t *testing.T) {
	const cluster = "base-only"
	forbiddenMessage := "backend service account cannot list secrets"
	pool, cm := newProductionAuthPool(t, &rest.Config{
		Host:        "https://kubernetes.invalid",
		BearerToken: "base-token",
		Transport: &informerStatusRoundTripper{
			code: http.StatusForbidden, reason: metav1.StatusReasonForbidden, message: forbiddenMessage,
		},
	}, cluster)
	cm.RecordProbeResult(cluster, nil)

	sibling := addOpenSibling(pool, cluster, "pods/default/base")
	mi, err := pool.GetOrCreate(context.Background(), cluster, "secrets", "default")
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool {
		c, _ := cm.GetCluster(cluster)
		return mi.IsInError() && c.Status == pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY
	}) {
		c, _ := cm.GetCluster(cluster)
		t.Fatalf("base Forbidden did not project truthful health: informerError=%v cluster=%+v", mi.IsInError(), c)
	}

	mi.errorStateMu.RLock()
	storedErr := mi.errorState.lastError
	mi.errorStateMu.RUnlock()
	if !apierrors.IsForbidden(storedErr) || !strings.Contains(storedErr.Error(), forbiddenMessage) {
		t.Fatalf("base episode lost typed cause: %v", storedErr)
	}
	c, _ := cm.GetCluster(cluster)
	if c.Reason != pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED ||
		!strings.Contains(c.ErrorMessage, forbiddenMessage) || cm.IsNeedsAuth(cluster) || pool.IsSuspended(cluster) {
		t.Fatalf("base projection was not truthful/retryable: cluster=%+v ownerNeedsAuth=%v suspended=%v",
			c, cm.IsNeedsAuth(cluster), pool.IsSuspended(cluster))
	}
	if stopChClosed(sibling) {
		t.Fatal("base credential rejection closed a sibling informer")
	}

	mi.handleRecovery()
	stillUnhealthy, _ := cm.GetCluster(cluster)
	if stillUnhealthy.Status != pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY ||
		!strings.Contains(stillUnhealthy.ErrorMessage, forbiddenMessage) {
		t.Fatalf("informer recovery synthesized global health without a real probe: %+v", stillUnhealthy)
	}

	// Only the normal health-validation path may establish global recovery.
	cm.RecordProbeResult(cluster, nil)
	recovered, _ := cm.GetCluster(cluster)
	if recovered.Status != pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY || recovered.ErrorMessage != "" {
		t.Fatalf("real health validation did not recover cluster: %+v", recovered)
	}
}

type blockingWatchBody struct {
	once sync.Once
	done chan struct{}
}

func newBlockingWatchBody() *blockingWatchBody {
	return &blockingWatchBody{done: make(chan struct{})}
}

func (b *blockingWatchBody) Read([]byte) (int, error) {
	<-b.done
	return 0, io.EOF
}

func (b *blockingWatchBody) Close() error {
	b.once.Do(func() { close(b.done) })
	return nil
}

type reviveIdentityRoundTripper struct {
	listCalls    atomic.Int32
	firstStarted chan struct{}
	releaseFirst chan struct{}
	releaseOnce  sync.Once
}

type delayedWatchSuccessRoundTripper struct {
	watchCalls      atomic.Int32
	oldWatchStarted chan struct{}
	releaseOldWatch chan struct{}
	releaseOnce     sync.Once
	oldBody         *blockingWatchBody
}

func (rt *delayedWatchSuccessRoundTripper) release() {
	rt.releaseOnce.Do(func() { close(rt.releaseOldWatch) })
}

func (rt *delayedWatchSuccessRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Query().Get("watch") == "true" {
		body := newBlockingWatchBody()
		if rt.watchCalls.Add(1) == 1 {
			rt.oldBody = body
			close(rt.oldWatchStarted)
			<-rt.releaseOldWatch
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     http.StatusText(http.StatusOK),
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       body,
			Request:    req,
		}, nil
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"1"},"items":[]}`)),
		Request: req,
	}, nil
}

func (rt *reviveIdentityRoundTripper) release() {
	rt.releaseOnce.Do(func() { close(rt.releaseFirst) })
}

func (rt *reviveIdentityRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Query().Get("watch") == "true" {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     http.StatusText(http.StatusOK),
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       newBlockingWatchBody(),
			Request:    req,
		}, nil
	}
	if rt.listCalls.Add(1) == 1 {
		close(rt.firstStarted)
		<-rt.releaseFirst
		return (&informerStatusRoundTripper{
			code: http.StatusForbidden, reason: metav1.StatusReasonForbidden,
			message: "late old-client Forbidden",
		}).RoundTrip(req)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"1"},"items":[]}`)),
		Request: req,
	}, nil
}

func TestProductionInformer_ReviveIgnoresLateOldClientClassification(t *testing.T) {
	const cluster = "revive-identity"
	rt := &reviveIdentityRoundTripper{
		firstStarted: make(chan struct{}),
		releaseFirst: make(chan struct{}),
	}
	t.Cleanup(rt.release)
	cfg := &rest.Config{
		Host:        "https://kubernetes.invalid",
		BearerToken: "base-token",
		Transport:   rt,
		Impersonate: rest.ImpersonationConfig{UserName: "old-viewer"},
	}
	pool, cm := newProductionAuthPool(t, cfg, cluster)
	cm.RecordProbeResult(cluster, nil)
	before, _ := cm.GetCluster(cluster)

	mi, err := pool.GetOrCreate(context.Background(), cluster, "pods", "default")
	if err != nil {
		t.Fatalf("initial GetOrCreate: %v", err)
	}
	select {
	case <-rt.firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("old generation LIST did not start")
	}

	if err := pool.SuspendCluster(cluster); err != nil {
		t.Fatalf("SuspendCluster: %v", err)
	}
	pool.ResumeCluster(cluster)
	// The revived client is deliberately non-impersonated. The old blocked LIST
	// must retain its old identity and then be ignored as a stale generation.
	cfg.Impersonate = rest.ImpersonationConfig{}
	revived, err := pool.GetOrCreate(context.Background(), cluster, "pods", "default")
	if err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}
	if revived != mi {
		t.Fatal("revive replaced ManagedInformer identity")
	}
	if !waitFor(t, 5*time.Second, revived.HasSynced) {
		t.Fatal("revived generation did not sync")
	}
	rt.release()
	time.Sleep(300 * time.Millisecond)

	after, _ := cm.GetCluster(cluster)
	if revived.IsInError() || after.Status != before.Status || after.Reason != before.Reason ||
		after.ErrorMessage != before.ErrorMessage || cm.IsNeedsAuth(cluster) || pool.IsSuspended(cluster) {
		t.Fatalf("late old-client callback affected revived state: informerError=%v before=%+v after=%+v owner=%v suspended=%v",
			revived.IsInError(), before, after, cm.IsNeedsAuth(cluster), pool.IsSuspended(cluster))
	}
	if revived.watchTerminated.Load() {
		t.Fatal("late old-client callback marked the revived watch generation terminated")
	}
}

func TestProductionInformer_ReviveRejectsDelayedOldWatchSuccess(t *testing.T) {
	const cluster = "revive-watch-success"
	rt := &delayedWatchSuccessRoundTripper{
		oldWatchStarted: make(chan struct{}),
		releaseOldWatch: make(chan struct{}),
	}
	t.Cleanup(rt.release)
	pool, _ := newProductionAuthPool(t, &rest.Config{
		Host:        "https://kubernetes.invalid",
		BearerToken: "base-token",
		Transport:   rt,
	}, cluster)
	mi, err := pool.GetOrCreate(context.Background(), cluster, "pods", "default")
	if err != nil {
		t.Fatalf("initial GetOrCreate: %v", err)
	}
	select {
	case <-rt.oldWatchStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("old generation Watch did not start")
	}

	if err := pool.SuspendCluster(cluster); err != nil {
		t.Fatalf("SuspendCluster: %v", err)
	}
	pool.ResumeCluster(cluster)
	if _, err := pool.GetOrCreate(context.Background(), cluster, "pods", "default"); err != nil {
		t.Fatalf("revive GetOrCreate: %v", err)
	}
	if !waitFor(t, 5*time.Second, func() bool {
		return rt.watchCalls.Load() >= 2 && mi.watchGeneration.Load() == 1
	}) {
		t.Fatalf("revived watch did not become current: calls=%d generation=%d",
			rt.watchCalls.Load(), mi.watchGeneration.Load())
	}

	newGenerationErr := errors.New("new generation remains in error")
	mi.handleError(newGenerationErr)
	mi.setWatchTerminated(newGenerationErr)
	rt.release()
	select {
	case <-rt.oldBody.done:
	case <-time.After(5 * time.Second):
		t.Fatal("stale successful raw watch was not stopped")
	}
	time.Sleep(100 * time.Millisecond)

	if got := mi.watchGeneration.Load(); got != 1 {
		t.Fatalf("stale successful watch advanced current generation to %d", got)
	}
	if !mi.watchTerminated.Load() || !mi.IsInError() {
		t.Fatalf("stale successful watch consumed or recovered new state: terminated=%v inError=%v",
			mi.watchTerminated.Load(), mi.IsInError())
	}
	mi.errorStateMu.RLock()
	last := mi.errorState.lastError
	mi.errorStateMu.RUnlock()
	if last != newGenerationErr {
		t.Fatalf("stale successful watch replaced new generation error: %v", last)
	}
}

func TestLateWatchForbiddenRetainsTypedStatusDespiteMisleadingText(t *testing.T) {
	mi := &ManagedInformer{
		logger:          signinTestLogger(t),
		errorState:      &errorState{},
		stopCh:          make(chan struct{}),
		key:             "late-watch/secrets",
		clusterName:     "late-watch",
		watchCloseGrace: time.Second,
	}
	mi.watchGeneration.Store(1)
	fake := watch.NewFake()
	wrapper := newErrorMonitoringWatchWrapper(fake, mi)
	mi.startErrorMonitoring(wrapper, 1)
	t.Cleanup(wrapper.Stop)

	fake.Error(&metav1.Status{
		Status:  metav1.StatusFailure,
		Reason:  metav1.StatusReasonForbidden,
		Code:    http.StatusForbidden,
		Message: "connection refused wording but RBAC denied the watch",
	})
	if !waitFor(t, 5*time.Second, mi.IsInError) {
		t.Fatal("late watch Forbidden was not recorded")
	}
	mi.errorStateMu.RLock()
	err := mi.errorState.lastError
	mi.errorStateMu.RUnlock()
	if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "RBAC denied the watch") {
		t.Fatalf("late watch error lost typed status or message: %v", err)
	}
	if errors.Is(err, errWatchClosed) {
		t.Fatalf("typed Forbidden was replaced by bare-close sentinel: %v", err)
	}
}

func TestLateWatchErrorFromStaleGenerationDoesNotPublishTermination(t *testing.T) {
	mi := &ManagedInformer{
		logger:      signinTestLogger(t),
		errorState:  &errorState{},
		stopCh:      make(chan struct{}),
		key:         "stale-watch/secrets",
		clusterName: "stale-watch",
	}
	mi.errorGeneration.Store(2)
	fake := watch.NewFake()
	wrapper := newErrorMonitoringWatchWrapper(fake, mi, func(err error) error {
		return &classifiedInformerError{
			result: kubernetes.AuthFailureResult{
				Kind: kubernetes.AuthFailureRequestForbidden,
				Err:  err,
			},
			generation: 1,
		}
	})
	t.Cleanup(wrapper.Stop)

	fake.Error(&metav1.Status{
		Status:  metav1.StatusFailure,
		Reason:  metav1.StatusReasonForbidden,
		Code:    http.StatusForbidden,
		Message: "late stale watch denial",
	})
	select {
	case <-wrapper.ResultChan():
	case <-time.After(time.Second):
		t.Fatal("watch wrapper did not process the stale error event")
	}

	if mi.watchTerminated.Load() {
		t.Fatal("stale watch error published termination state into the current generation")
	}
	select {
	case err := <-wrapper.errorCh:
		t.Fatalf("stale watch error reached the current generation: %v", err)
	default:
	}
}

func TestClassifiedErrorProjectionSerializesWithRevive(t *testing.T) {
	mi := &ManagedInformer{
		logger:      signinTestLogger(t),
		errorState:  &errorState{},
		key:         "projection-race/secrets",
		clusterName: "projection-race",
	}
	mi.errorGeneration.Store(1)
	projectionStarted := make(chan struct{})
	releaseProjection := make(chan struct{})
	handleDone := make(chan struct{})
	go func() {
		defer close(handleDone)
		mi.handleError(&classifiedInformerError{
			result: kubernetes.AuthFailureResult{
				Kind: kubernetes.AuthFailureBaseCredentials,
				Err:  apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "private", errors.New("base denied")),
			},
			generation: 1,
			onBaseCredentialsFailure: func(kubernetes.AuthFailureResult) {
				close(projectionStarted)
				<-releaseProjection
			},
		})
	}()
	select {
	case <-projectionStarted:
	case <-time.After(time.Second):
		t.Fatal("classified projection did not start")
	}

	reviveAcquired := make(chan struct{})
	go func() {
		mi.reviveMu.Lock()
		close(reviveAcquired)
		mi.reviveMu.Unlock()
	}()
	premature := false
	select {
	case <-reviveAcquired:
		premature = true
	case <-time.After(50 * time.Millisecond):
	}
	close(releaseProjection)
	select {
	case <-handleDone:
	case <-time.After(time.Second):
		t.Fatal("classified error handler did not complete")
	}
	select {
	case <-reviveAcquired:
	case <-time.After(time.Second):
		t.Fatal("revive guard did not release after classified projection")
	}
	if premature {
		t.Fatal("revive began while a current generation was still projecting its classified error")
	}
}

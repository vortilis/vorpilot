// cluster_source_test.go covers the ClusterService side of an extension's hooks
// (cluster_source.go) with fake hooks:
//   - no hooks: the ClusterManager path, a key outside kubeconfig is NotFound,
//     one direct projection for list / get / watch;
//   - ClusterScope: the kubeconfig lookup comes first (a context named like a remote key is
//     probed as usual), a context the scope hides answers exactly like an
//     absent one and starts nothing, a scope error stops the RPC before any
//     side effect, an unknown key gets the scope's answer, ForceRevalidate("")
//     asks DirectCount, then RevalidateAll, then validates;
//   - ClusterSource: list / get pass through, ErrClusterNotFound gets the
//     direct path's NotFound text, other errors are returned as they are;
//     WatchClusters sends the snapshot as ADDED, forwards every update, ends
//     with the subscription's error or the client's, and closes it.
//
// What an extension's catalog answers through these hooks is covered by the
// extension's own tests.
package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/pkg/logger"
)

const seamTestRemoteKey = "remote-3f2b9c1e-0000-4000-8000-000000000001"

// fakeClusterScope records every call; hidden contexts are invisible, a nil
// probe / revalidate leaves unknown keys NotFound.
type fakeClusterScope struct {
	mu         sync.Mutex
	calls      []string
	hidden     map[string]bool
	visibleErr error
	count      func(int) int
	countErr   error
	probe      *pbv1.ProbeClusterResponse
	revalidate *bool
}

func (f *fakeClusterScope) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeClusterScope) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeClusterScope) DirectVisible(_ context.Context, key string) (bool, error) {
	f.record("visible:" + key)
	if f.visibleErr != nil {
		return false, f.visibleErr
	}
	return !f.hidden[key], nil
}

func (f *fakeClusterScope) DirectCount(context.Context) (func(int) int, error) {
	f.record("count")
	if f.countErr != nil {
		return nil, f.countErr
	}
	if f.count == nil {
		return func(count int) int { return count }, nil
	}
	return f.count, nil
}

func (f *fakeClusterScope) ProbeUnknownKey(_ context.Context, key string) (*pbv1.ProbeClusterResponse, bool) {
	f.record("probe:" + key)
	return f.probe, f.probe != nil
}

func (f *fakeClusterScope) RevalidateUnknownKey(_ context.Context, key string) (bool, bool) {
	f.record("revalidate:" + key)
	if f.revalidate == nil {
		return false, false
	}
	return *f.revalidate, true
}

func (f *fakeClusterScope) RevalidateAll(context.Context) {
	f.record("all")
}

func boolPtr(value bool) *bool { return &value }

// TestClusterScope_NoneLeavesUnknownKeysNotFound: without a scope (Desktop,
// Server CE) a key outside kubeconfig is NotFound.
func TestClusterScope_NoneLeavesUnknownKeysNotFound(t *testing.T) {
	svc, _ := createTestClusterService(t)

	_, err := svc.ProbeCluster(context.Background(), &pbv1.ProbeClusterRequest{ClusterName: seamTestRemoteKey})
	assert.Equal(t, codes.NotFound, status.Code(err))
	_, err = svc.ForceRevalidate(context.Background(), &pbv1.ForceRevalidateRequest{ClusterName: seamTestRemoteKey})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// TestClusterScope_KubeconfigContextComesFirst: a visible kubeconfig context
// named like a remote key is probed and revalidated like any other; the scope's
// unknown-key answer is never asked.
func TestClusterScope_KubeconfigContextComesFirst(t *testing.T) {
	const directRC = "remote-direct-0001"
	svc, cm := createTestClusterServiceWithContext(t, directRC)
	scope := &fakeClusterScope{
		probe:      &pbv1.ProbeClusterResponse{Status: pbv1.ClusterStatus_CLUSTER_STATUS_DEGRADED},
		revalidate: boolPtr(false),
	}
	svc.SetClusterScope(scope)

	probe, err := svc.ProbeCluster(context.Background(), &pbv1.ProbeClusterRequest{ClusterName: directRC})
	require.NoError(t, err)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, probe.GetStatus(), "the async probe accept, not the scope's answer")
	waitForClusterStatus(t, cm, directRC, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY)

	revalidate, err := svc.ForceRevalidate(context.Background(), &pbv1.ForceRevalidateRequest{ClusterName: directRC})
	require.NoError(t, err)
	assert.True(t, revalidate.GetValidationTriggered())
	assert.Equal(t, int32(1), revalidate.GetClustersCount())
	waitForDiscoveryUpdate(t, cm, directRC)
	assert.Equal(t, []string{"visible:" + directRC, "visible:" + directRC}, scope.recorded())
}

// TestClusterScope_HiddenContextAnswersAsAbsent: a context the scope hides
// gets exactly the NotFound of an absent one with nothing probed — or the
// scope's unknown-key answer when it gives one.
func TestClusterScope_HiddenContextAnswersAsAbsent(t *testing.T) {
	svc, cm := createTestClusterServiceWithContexts(t, "visible", "hidden")
	scope := &fakeClusterScope{hidden: map[string]bool{"hidden": true}}
	svc.SetClusterScope(scope)
	ctx := context.Background()

	_, absentProbe := svc.ProbeCluster(ctx, &pbv1.ProbeClusterRequest{ClusterName: "absent"})
	_, hiddenProbe := svc.ProbeCluster(ctx, &pbv1.ProbeClusterRequest{ClusterName: "hidden"})
	assert.Equal(t, codes.NotFound, status.Code(hiddenProbe))
	assert.Equal(t, strings.ReplaceAll(status.Convert(absentProbe).Message(), "absent", "hidden"), status.Convert(hiddenProbe).Message())
	_, absentRevalidate := svc.ForceRevalidate(ctx, &pbv1.ForceRevalidateRequest{ClusterName: "absent"})
	_, hiddenRevalidate := svc.ForceRevalidate(ctx, &pbv1.ForceRevalidateRequest{ClusterName: "hidden"})
	assert.Equal(t, codes.NotFound, status.Code(hiddenRevalidate))
	assert.Equal(t, strings.ReplaceAll(status.Convert(absentRevalidate).Message(), "absent", "hidden"), status.Convert(hiddenRevalidate).Message())
	cluster, _ := cm.GetClusterByName("hidden")
	assert.True(t, cluster.LastCheck.IsZero(), "nothing was probed for the hidden context")

	scope.probe = &pbv1.ProbeClusterResponse{Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN}
	scope.revalidate = boolPtr(false)
	probe, err := svc.ProbeCluster(ctx, &pbv1.ProbeClusterRequest{ClusterName: "hidden"})
	require.NoError(t, err)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, probe.GetStatus(), "a hidden key takes the unknown-key answer")
	revalidate, err := svc.ForceRevalidate(ctx, &pbv1.ForceRevalidateRequest{ClusterName: "hidden"})
	require.NoError(t, err)
	assert.False(t, revalidate.GetValidationTriggered())
	cluster, _ = cm.GetClusterByName("hidden")
	assert.True(t, cluster.LastCheck.IsZero())

	started := time.Now()
	probe, err = svc.ProbeCluster(ctx, &pbv1.ProbeClusterRequest{ClusterName: "visible"})
	require.NoError(t, err)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, probe.GetStatus())
	waitForProbeResult(t, cm, "visible", started)
}

// TestClusterScope_ErrorStopsBeforeAnySideEffect: a DirectVisible error (e.g.
// policy not loaded → Unavailable) is the answer of Probe / ForceRevalidate of
// one key, a DirectCount error the answer of ForceRevalidate(""), before
// anything is probed, scheduled or validated.
func TestClusterScope_ErrorStopsBeforeAnySideEffect(t *testing.T) {
	svc, cm := createTestClusterServiceWithContexts(t, "visible")
	notLoaded := status.Error(codes.Unavailable, "cluster visibility policy is not loaded")
	scope := &fakeClusterScope{visibleErr: notLoaded, countErr: notLoaded}
	svc.SetClusterScope(scope)
	ctx := context.Background()

	_, err := svc.ProbeCluster(ctx, &pbv1.ProbeClusterRequest{ClusterName: "visible"})
	assert.Equal(t, notLoaded, err)
	_, err = svc.ForceRevalidate(ctx, &pbv1.ForceRevalidateRequest{ClusterName: "visible"})
	assert.Equal(t, notLoaded, err)
	_, err = svc.ForceRevalidate(ctx, &pbv1.ForceRevalidateRequest{})
	assert.Equal(t, notLoaded, err)

	assert.Equal(t, []string{"visible:visible", "visible:visible", "count"}, scope.recorded(),
		"neither the unknown-key answer nor RevalidateAll after an error")
	cluster, _ := cm.GetClusterByName("visible")
	assert.True(t, cluster.LastCheck.IsZero(), "nothing was probed")
	_, lastValidation := cm.GetValidationState()
	assert.True(t, lastValidation.IsZero(), "nothing was validated")
}

// TestClusterScope_UnknownKeyAnswers: a key outside kubeconfig gets the
// scope's answer as it is; remote clusters never enter clusters_count.
func TestClusterScope_UnknownKeyAnswers(t *testing.T) {
	svc, _ := createTestClusterService(t)
	scope := &fakeClusterScope{
		probe:      &pbv1.ProbeClusterResponse{Status: pbv1.ClusterStatus_CLUSTER_STATUS_DEGRADED, ErrorMessage: "no tunnel is connected"},
		revalidate: boolPtr(true),
	}
	svc.SetClusterScope(scope)
	ctx := context.Background()

	probe, err := svc.ProbeCluster(ctx, &pbv1.ProbeClusterRequest{ClusterName: seamTestRemoteKey})
	require.NoError(t, err)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_DEGRADED, probe.GetStatus())
	assert.Equal(t, "no tunnel is connected", probe.GetErrorMessage())
	revalidate, err := svc.ForceRevalidate(ctx, &pbv1.ForceRevalidateRequest{ClusterName: seamTestRemoteKey})
	require.NoError(t, err)
	assert.True(t, revalidate.GetValidationTriggered())
	assert.Zero(t, revalidate.GetClustersCount(), "remote clusters never enter clusters_count")

	scope.revalidate = boolPtr(false)
	revalidate, err = svc.ForceRevalidate(ctx, &pbv1.ForceRevalidateRequest{ClusterName: seamTestRemoteKey})
	require.NoError(t, err)
	assert.False(t, revalidate.GetValidationTriggered())

	scope.probe, scope.revalidate = nil, nil
	_, err = svc.ProbeCluster(ctx, &pbv1.ProbeClusterRequest{ClusterName: seamTestRemoteKey})
	assert.Equal(t, codes.NotFound, status.Code(err), "ok=false keeps NotFound")
	_, err = svc.ForceRevalidate(ctx, &pbv1.ForceRevalidateRequest{ClusterName: seamTestRemoteKey})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// TestClusterScope_RevalidateAllAfterCountThenValidation: ForceRevalidate("")
// maps ClusterManager's count through DirectCount, schedules RevalidateAll
// and then validates every kubeconfig cluster.
func TestClusterScope_RevalidateAllAfterCountThenValidation(t *testing.T) {
	svc, cm := createTestClusterServiceWithContexts(t, "a", "b", "c")
	scope := &fakeClusterScope{count: func(count int) int { return count - 1 }}
	svc.SetClusterScope(scope)

	resp, err := svc.ForceRevalidate(context.Background(), &pbv1.ForceRevalidateRequest{})
	require.NoError(t, err)
	assert.True(t, resp.GetValidationTriggered())
	assert.Equal(t, int32(2), resp.GetClustersCount(), "the count the caller sees")
	assert.Equal(t, []string{"count", "all"}, scope.recorded())
	waitForForcedValidation(t, cm)
}

// TestClusterManagerPath_UsesSingleDirectProjection: without a source,
// ListClusters, GetCluster and the WatchClusters snapshot publish direct
// clusters through kubernetes.DirectClusterProto — id = context,
// provider = DIRECT, no phase.
func TestClusterManagerPath_UsesSingleDirectProjection(t *testing.T) {
	svc, cm := createTestClusterService(t)
	name := testClusterName(t, cm)

	list, err := svc.ListClusters(context.Background(), &pbv1.ListClustersRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetClusters(), 1)
	info := list.GetClusters()[0]
	assert.Equal(t, name, info.GetId())
	assert.Equal(t, pbv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT, info.GetProvider())
	assert.Equal(t, pbv1.ClusterPhase_CLUSTER_PHASE_UNSPECIFIED, info.GetPhase())
	assert.True(t, info.GetIsActive())

	got, err := svc.GetCluster(context.Background(), &pbv1.GetClusterRequest{Name: name})
	require.NoError(t, err)
	assert.Equal(t, pbv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT, got.GetCluster().GetProvider())
	assert.Equal(t, info.GetStatus(), got.GetCluster().GetStatus())

	// A cancelled stream still sends the snapshot before observing ctx.Done.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stream := &MockWatchClustersServer{ctx: ctx}
	assert.ErrorIs(t, svc.WatchClusters(&emptypb.Empty{}, stream), context.Canceled)
	require.Len(t, stream.updates, 1)
	assert.Equal(t, name, stream.updates[0].GetCluster().GetId())
	assert.Equal(t, pbv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT, stream.updates[0].GetCluster().GetProvider())
}

// --- ClusterSource ---

// fakeClusterSource answers from fixed values; its subscription delivers
// updates and then ends with end.
type fakeClusterSource struct {
	list         *pbv1.ListClustersResponse
	listErr      error
	infos        map[string]*pbv1.ClusterInfo
	getErr       error
	snapshot     []*pbv1.Cluster
	subscribeErr error
	subscription *fakeClusterSubscription
}

func (f *fakeClusterSource) List(context.Context) (*pbv1.ListClustersResponse, error) {
	return f.list, f.listErr
}

func (f *fakeClusterSource) Get(_ context.Context, key string) (*pbv1.ClusterInfo, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if info, ok := f.infos[key]; ok {
		return info, nil
	}
	return nil, ErrClusterNotFound
}

func (f *fakeClusterSource) Subscribe(context.Context) (ClusterSubscription, []*pbv1.Cluster, error) {
	if f.subscribeErr != nil {
		return nil, nil, f.subscribeErr
	}
	return f.subscription, f.snapshot, nil
}

// fakeClusterSubscription hands out queued updates, then heartbeats; with
// endAfter set it ends with endErr once it handed out that many heartbeats.
type fakeClusterSubscription struct {
	updates    chan *pbv1.ClusterUpdate
	end        chan error
	closed     chan struct{}
	once       sync.Once
	closes     int
	heartbeats int
	endAfter   int
	endErr     error
}

func newFakeClusterSubscription() *fakeClusterSubscription {
	return &fakeClusterSubscription{
		updates: make(chan *pbv1.ClusterUpdate, 4), end: make(chan error, 1), closed: make(chan struct{}),
	}
}

func (f *fakeClusterSubscription) Next(ctx context.Context, heartbeat <-chan time.Time) (*pbv1.ClusterUpdate, error) {
	if f.endAfter > 0 && f.heartbeats >= f.endAfter {
		return nil, f.endErr
	}
	select {
	case update := <-f.updates:
		return update, nil
	case err := <-f.end:
		return nil, err
	case <-heartbeat:
		f.heartbeats++
		return &pbv1.ClusterUpdate{Action: pbv1.ClusterUpdate_HEARTBEAT}, nil
	case <-ctx.Done():
		return nil, status.Error(codes.Unavailable, "subscription ended") // not the client's error
	}
}

func (f *fakeClusterSubscription) Close() {
	f.closes++
	f.once.Do(func() { close(f.closed) })
}

func newSourceService(t *testing.T, source ClusterSource, heartbeat time.Duration) *ClusterService {
	t.Helper()
	log, err := logger.New(&logger.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = log.Close() })
	svc := NewClusterService(nil, nil, heartbeat, nil, log)
	svc.SetClusterSource(source)
	return svc
}

// TestClusterSource_ListAndGetPassThrough: answers come from the source;
// ErrClusterNotFound becomes the direct path's NotFound text, any other
// error is returned as it is; an empty name never reaches the source.
func TestClusterSource_ListAndGetPassThrough(t *testing.T) {
	source := &fakeClusterSource{
		list:  &pbv1.ListClustersResponse{Clusters: []*pbv1.ClusterInfo{{Id: "a"}}, ValidationInProgress: true},
		infos: map[string]*pbv1.ClusterInfo{"a": {Id: "a"}},
	}
	svc := newSourceService(t, source, time.Hour)
	ctx := context.Background()

	list, err := svc.ListClusters(ctx, &pbv1.ListClustersRequest{})
	require.NoError(t, err)
	assert.Same(t, source.list, list)
	got, err := svc.GetCluster(ctx, &pbv1.GetClusterRequest{Name: "a"})
	require.NoError(t, err)
	assert.Same(t, source.infos["a"], got.GetCluster())

	direct, _ := createTestClusterService(t)
	_, absent := direct.GetCluster(ctx, &pbv1.GetClusterRequest{Name: "missing"})
	_, err = svc.GetCluster(ctx, &pbv1.GetClusterRequest{Name: "missing"})
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, status.Convert(absent).Message(), status.Convert(err).Message(), "the direct path's NotFound text")

	_, err = svc.GetCluster(ctx, &pbv1.GetClusterRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	unavailable := status.Error(codes.Unavailable, "cluster catalog is not running")
	source.listErr, source.getErr = unavailable, unavailable
	_, err = svc.ListClusters(ctx, &pbv1.ListClustersRequest{})
	assert.Equal(t, unavailable, err)
	_, err = svc.GetCluster(ctx, &pbv1.GetClusterRequest{Name: "a"})
	assert.Equal(t, unavailable, err)
}

// TestClusterSource_WatchSnapshotUpdatesAndEnd: the snapshot goes out as
// ADDED, then every update and a heartbeat per tick; the subscription's error
// ends the stream as it is, and the subscription is closed.
func TestClusterSource_WatchSnapshotUpdatesAndEnd(t *testing.T) {
	subscription := newFakeClusterSubscription()
	source := &fakeClusterSource{
		snapshot:     []*pbv1.Cluster{{Id: "a"}, {Id: "b"}},
		subscription: subscription,
	}
	svc := newSourceService(t, source, 10*time.Millisecond)
	stream := &MockWatchClustersServer{ctx: context.Background()}
	subscription.updates <- &pbv1.ClusterUpdate{Action: pbv1.ClusterUpdate_REMOVED, Cluster: &pbv1.Cluster{Id: "a"}}
	overflow := status.Error(codes.ResourceExhausted, "subscriber overflow")
	subscription.endAfter, subscription.endErr = 2, overflow // a few heartbeats first

	err := svc.WatchClusters(&emptypb.Empty{}, stream)
	assert.Equal(t, overflow, err)
	<-subscription.closed
	assert.Equal(t, 1, subscription.closes)

	require.Len(t, stream.updates, 5)
	assert.Equal(t, pbv1.ClusterUpdate_ADDED, stream.updates[0].GetAction())
	assert.Equal(t, "a", stream.updates[0].GetCluster().GetId())
	assert.Equal(t, pbv1.ClusterUpdate_ADDED, stream.updates[1].GetAction())
	assert.Equal(t, "b", stream.updates[1].GetCluster().GetId())
	assert.Equal(t, pbv1.ClusterUpdate_REMOVED, stream.updates[2].GetAction())
	for _, update := range stream.updates[3:] {
		assert.Equal(t, pbv1.ClusterUpdate_HEARTBEAT, update.GetAction())
	}
}

// TestClusterSource_WatchEndings: a client that went away keeps its own error
// whatever the subscription answers; a Subscribe error is the stream's answer.
func TestClusterSource_WatchEndings(t *testing.T) {
	subscription := newFakeClusterSubscription()
	source := &fakeClusterSource{subscription: subscription}
	svc := newSourceService(t, source, time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := svc.WatchClusters(&emptypb.Empty{}, &MockWatchClustersServer{ctx: ctx})
	assert.True(t, errors.Is(err, context.Canceled), "the client's error, not the subscription's: %v", err)
	<-subscription.closed

	source.subscribeErr = status.Error(codes.Unavailable, "cluster catalog is not running")
	err = svc.WatchClusters(&emptypb.Empty{}, &MockWatchClustersServer{ctx: context.Background()})
	assert.Equal(t, source.subscribeErr, err)
}

// discovery_hook_test.go covers the DiscoveryService side of an extension's
// discovery hook with a fake hook: without it every cluster_id is
// served from the cache path (whatever its shape, no membership check); a
// handled key ends with the hook's result; an unhandled one goes to the cache
// path; and the stream is scoped to its cluster (visibility closure) before the
// hook runs, with the NotFound of a hidden cluster. What the extension answers
// is covered by the extension's own tests.
package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/kubernetes"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// fakeDiscoveryHook answers every key with handled/err and records what was
// scoped before it ran.
type fakeDiscoveryHook struct {
	handled bool
	err     error

	mu           sync.Mutex
	calls        []string
	scopedBefore []bool
	scope        *recordedStreamScope
}

func (f *fakeDiscoveryHook) ServeDiscovery(stream pbv1.DiscoveryService_WatchKubernetesApiDiscoveryServer, clusterID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, clusterID)
	f.scopedBefore = append(f.scopedBefore, f.scope != nil && f.scope.cluster() == clusterID)
	return f.handled, f.err
}

// recordedStreamScope is the scope function a stream gate puts into the
// stream's context.
type recordedStreamScope struct {
	mu        sync.Mutex
	clusterID string
	refusal   func() error
}

func (r *recordedStreamScope) scope(_ context.Context, clusterID string, refusal func() error) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clusterID, r.refusal = clusterID, refusal
	return true
}

func (r *recordedStreamScope) cluster() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.clusterID
}

func newHookDiscoveryService(t *testing.T) *DiscoveryService {
	t.Helper()
	log, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	require.NoError(t, err)
	cache := kubernetes.NewDiscoveryCache("any", log)
	cache.SetNotifier(kubernetes.NewDiscoveryNotifier("any", time.Second, log))
	return NewDiscoveryService(&mockClusterManager{cache: cache}, nil, time.Hour, log)
}

// watchBriefly runs one discovery watch for a short while and returns what it
// sent and how it ended.
func watchBriefly(t *testing.T, svc *DiscoveryService, ctx context.Context, clusterID string) ([]*pbv1.ApiDiscoverySnapshot, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	stream := &mockWatchApiDiscoveryServer{ctx: ctx}
	err := svc.WatchKubernetesApiDiscovery(&pbv1.WatchApiDiscoveryRequest{ClusterId: clusterID}, stream)
	return stream.snapshots, err
}

// TestDiscoveryHook_NoneServesEveryKeyFromTheCache is the regression guard of
// every deployment without the hook: any cluster_id is served from
// GetOrCreateDiscoveryCache, one shaped like a remote key included, with no
// membership check.
func TestDiscoveryHook_NoneServesEveryKeyFromTheCache(t *testing.T) {
	svc := newHookDiscoveryService(t)
	for _, id := range []string{"never-heard-of", "remote-3f2b9c1e-0000-4000-8000-000000000001"} {
		snapshots, err := watchBriefly(t, svc, context.Background(), id)
		assert.NoError(t, err)
		require.NotEmpty(t, snapshots, id)
		assert.Equal(t, id, snapshots[0].GetClusterId())
		assert.Empty(t, snapshots[0].GetResources())
	}
}

// TestDiscoveryHook_HandledAndUnhandled: a handled key ends with the hook's
// result and sends nothing of the cache path; an unhandled key is served from
// the cache.
func TestDiscoveryHook_HandledAndUnhandled(t *testing.T) {
	svc := newHookDiscoveryService(t)
	hidden := status.Error(codes.NotFound, "cluster not found")
	hook := &fakeDiscoveryHook{handled: true, err: hidden}
	svc.SetDiscoveryHook(hook)

	snapshots, err := watchBriefly(t, svc, context.Background(), "remote-hidden")
	assert.Equal(t, hidden, err)
	assert.Empty(t, snapshots, "a handled key never reaches the cache path")

	hook.handled, hook.err = false, nil
	snapshots, err = watchBriefly(t, svc, context.Background(), "ctx-a")
	assert.NoError(t, err)
	require.NotEmpty(t, snapshots)
	assert.Equal(t, "ctx-a", snapshots[0].GetClusterId())
	assert.Equal(t, []string{"remote-hidden", "ctx-a"}, hook.calls)

	_, err = watchBriefly(t, svc, context.Background(), "")
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Len(t, hook.calls, 2, "an empty cluster_id never reaches the hook")
}

// TestDiscoveryHook_StreamScopedBeforeTheHook: the stream is bound to its
// cluster before the hook decides, and a closure answers NotFound, as for a
// cluster that does not exist.
func TestDiscoveryHook_StreamScopedBeforeTheHook(t *testing.T) {
	svc := newHookDiscoveryService(t)
	scope := &recordedStreamScope{}
	hook := &fakeDiscoveryHook{handled: true, scope: scope}
	svc.SetDiscoveryHook(hook)

	ctx := clusteraccess.WithStreamScope(context.Background(), scope.scope)
	_, err := watchBriefly(t, svc, ctx, "ctx-a")
	require.NoError(t, err)
	assert.Equal(t, []bool{true}, hook.scopedBefore)
	refusal := scope.refusal()
	assert.Equal(t, codes.NotFound, status.Code(refusal))
	assert.Equal(t, "cluster not found", status.Convert(refusal).Message())
}

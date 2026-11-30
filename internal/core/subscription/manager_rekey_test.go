// manager_rekey_test.go — an open subscription follows a binding
// change that widens its informer identity by moving to the new informer
// without closing the stream; a narrower identity leaves it alone; a retired
// handler never acts on the stream; a swap waiting for the loop is released
// exactly once.
package subscription

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes/access"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

type rekeyStream struct {
	*MockServerStream
	bulkStarts atomic.Int32
}

func newRekeyStream(ctx context.Context) *rekeyStream {
	stream := &rekeyStream{}
	stream.MockServerStream = &MockServerStream{ctx: ctx, OnSend: func(msg interface{}) {
		if update, ok := msg.(*pbv1.ResourceUpdate); ok && update.EventType == pbv1.ResourceUpdate_BULK_SYNC_START {
			stream.bulkStarts.Add(1)
		}
	}}
	return stream
}

func newRekeyManager(t *testing.T) (*SubscriptionManager, *access.TestBindings, *informer.InformerPool) {
	t.Helper()
	manager, pool := newIdentityManager(t, true)
	registry, bindings := access.NewMutableGrantedRegistryForTesting(serverScopeBackend{}, access.Config{}, identityLogger(t))
	t.Cleanup(registry.Stop)
	manager.SetAccessRegistry(registry)
	return manager, bindings, pool
}

func subscribeLive(t *testing.T, manager *SubscriptionManager, user string, groups ...string) (*Subscription, *rekeyStream) {
	t.Helper()
	stream := newRekeyStream(identity.ContextWithIdentity(context.Background(), user, groups))
	sub, err := manager.Subscribe(SubscribeRequest{ClusterName: "c1", ResourceType: "pods", Namespace: "default"}, stream)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return sub.GetStatus() == LIVE }, 5*time.Second, 10*time.Millisecond)
	t.Cleanup(func() { _ = manager.Unsubscribe(sub.GetSubscriptionID()) })
	return sub, stream
}

func boundInformer(sub *Subscription) *informer.ManagedInformer {
	mi, _ := sub.boundSource().sourceInformer()
	return mi
}

func TestRekey_WidenedIdentityMovesTheSubscription(t *testing.T) {
	manager, bindings, _ := newRekeyManager(t)
	bindings.Set("default", "vorpilot:dev")
	alice, aliceStream := subscribeLive(t, manager, "alice@example.com", "dev", "qa")
	bob, _ := subscribeLive(t, manager, "bob@example.com", "dev")
	shared := boundInformer(alice)
	require.Same(t, shared, boundInformer(bob))
	startsBefore := aliceStream.bulkStarts.Load()

	bindings.Set("default", "vorpilot:dev", "vorpilot:qa") // qa is named now: Alice's identity widens

	require.Eventually(t, func() bool { return boundInformer(alice) != shared }, 5*time.Second, 10*time.Millisecond,
		"Alice moves to the informer of {dev, qa}")
	current, _ := alice.identity.currentIdentity()
	assert.Equal(t, []string{"dev", "qa"}, current.Groups)
	assert.Same(t, shared, boundInformer(bob), "Bob has no qa: he stays")
	require.Eventually(t, func() bool { return shared.GetRefCount() == 1 }, 5*time.Second, 10*time.Millisecond,
		"Alice's reference on the old informer is given back after the bulk sync")
	require.Eventually(t, func() bool { return aliceStream.bulkStarts.Load() > startsBefore }, 5*time.Second, 10*time.Millisecond,
		"the stream gets a recovery bulk sync from the new informer")
	require.Eventually(t, func() bool { return alice.GetStatus() == LIVE }, 5*time.Second, 10*time.Millisecond)
	assert.NoError(t, alice.ctx.Err(), "the stream stays open")
}

func TestRekey_NarrowerIdentityStays(t *testing.T) {
	manager, bindings, _ := newRekeyManager(t)
	bindings.Set("default", "vorpilot:dev", "vorpilot:qa")
	alice, _ := subscribeLive(t, manager, "alice@example.com", "dev", "qa")
	before := boundInformer(alice)

	bindings.Set("default", "vorpilot:dev") // qa no longer named: the {dev, qa} informer reads the same

	time.Sleep(300 * time.Millisecond)
	assert.Same(t, before, boundInformer(alice))
}

// A retired handler's error callbacks do nothing: no ERROR, no close.
func TestRetiredHandler_DoesNotActOnTheStream(t *testing.T) {
	sm := setupBatchTestManager(t)
	stream := &MockServerStream{ctx: context.Background()}
	sub := createCycleTestSubscription(stream)
	defer sub.cancel()
	handler := &subscriptionEventHandler{subscription: sub, manager: sm, generation: 1}
	sub.sourceGeneration.Store(1)

	handler.OnError(errors.New("forbidden"))
	sent := len(stream.sentMessages)
	require.Positive(t, sent, "the first error reaches the client")

	wasInError, _, _ := handler.retire()
	assert.True(t, wasInError)
	handler.OnError(errors.New("forbidden again"))
	handler.OnRecovery()
	handler.closeTimedOutSubscription(errorTimeoutState{}, "test")
	handler.closeEndedSubscription(errors.New("ended"))
	assert.Len(t, stream.sentMessages, sent, "nothing more reaches the client")
	assert.NoError(t, sub.ctx.Err(), "and the stream is not closed")
	_, active := handler.errorTimeoutState()
	assert.False(t, active, "the timeout monitor has nothing to watch")
}

// An event of a generation the subscription left is dropped at dequeue.
func TestStaleSourceEvent(t *testing.T) {
	sub := &Subscription{}
	sub.sourceGeneration.Store(2)
	assert.True(t, staleSourceEvent(sub, ResourceEvent{SourceGeneration: 1}))
	assert.False(t, staleSourceEvent(sub, ResourceEvent{SourceGeneration: 2}))
	assert.False(t, staleSourceEvent(sub, ResourceEvent{}), "enrichment and control events carry none")
}

// A swap superseded by a newer one, or offered after the subscription ended,
// gives its informer back; the loop takes the one left.
func TestOfferSwap_ReleasesExactlyOnce(t *testing.T) {
	manager, pool := newIdentityManager(t, false)
	take := func(namespace string) *informer.ManagedInformer {
		mi, err := pool.GetOrCreate(context.Background(), "c1", "pods", namespace)
		require.NoError(t, err)
		return mi
	}
	ctx, cancel := context.WithCancel(context.Background())
	sub := &Subscription{ctx: ctx, cancel: cancel, swapSignal: make(chan struct{}, 1)}

	first, second := take("a"), take("b")
	assert.False(t, sub.offerSwap(&sourceSwap{manager: manager, source: first}))
	assert.True(t, sub.offerSwap(&sourceSwap{manager: manager, source: second}), "the waiting swap is superseded")
	assert.EqualValues(t, 0, first.GetRefCount(), "the superseded informer is released")
	assert.EqualValues(t, 1, second.GetRefCount(), "the waiting one is kept for the loop")

	cancel()
	third := take("c")
	sub.offerSwap(&sourceSwap{manager: manager, source: third})
	assert.EqualValues(t, 0, third.GetRefCount(), "offered after the end: released at once")
	assert.EqualValues(t, 0, second.GetRefCount(), "the one that waited went with it")
	sub.dropPendingSwap()
	assert.EqualValues(t, 0, second.GetRefCount(), "and never twice")
}

// Audit P1-1: a swap offered while the subscription is still setting up is
// released when the handler ends, whatever path it ends on.
func TestSubscriptionEventHandler_ReleasesAPendingSwap(t *testing.T) {
	manager, pool := newIdentityManager(t, false)
	pending, err := pool.GetOrCreate(context.Background(), "c1", "pods", "a")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	sub := &Subscription{ctx: ctx, cancel: cancel, swapSignal: make(chan struct{}, 1),
		eventChannel: make(chan ResourceEvent, 1), resyncSignal: make(chan struct{}, 1),
		stream: &MockServerStream{ctx: ctx}, stats: &SubscriptionStats{}, hybridBuffer: NewHybridBuffer(10)}
	sub.offerSwap(&sourceSwap{manager: manager, source: pending})
	require.EqualValues(t, 1, pending.GetRefCount(), "offered while the subscription is alive: kept")

	cancel()
	manager.subscriptionEventHandler(sub, informer.NewDeniedSource(errors.New("refused")))
	assert.EqualValues(t, 0, pending.GetRefCount(), "the handler ended: the offered informer is released")
}

// Audit P3-A: an error callback racing the retirement either acts before it
// or not at all — never a timeout close after it.
func TestRetire_RacesErrorCallbacks(t *testing.T) {
	sm := setupBatchTestManager(t)
	sub := createCycleTestSubscription(&MockServerStream{ctx: context.Background()})
	defer sub.cancel()
	handler := &subscriptionEventHandler{subscription: sub, manager: sm, generation: 1}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			handler.OnError(errors.New("forbidden"))
			handler.OnRetrying(errors.New("forbidden"))
			if i%50 == 0 {
				handler.OnRecovery()
			}
		}
	}()
	handler.retire()
	<-done
	handler.closeTimedOutSubscription(errorTimeoutState{}, "test")
	_, active := handler.errorTimeoutState()
	assert.False(t, active, "no error episode survives the retirement")
	assert.NoError(t, sub.ctx.Err(), "the stream is never closed by a retired handler")
}

// TestCallerFacingMessage: the registry's source rewrites a refusal of its
// shared user; without a registry the message stays as it is.
func TestCallerFacingMessage(t *testing.T) {
	registry := access.NewGrantedRegistryForTesting(serverScopeBackend{}, nil, access.Config{}, nil)
	t.Cleanup(registry.Stop)
	refusal := `pods is forbidden: User "` + access.TestSharedUser + `" cannot list resource "pods" in API group "" in the namespace "team-a"`
	assert.Equal(t, `pods is forbidden: Your groups cannot list resource "pods" in API group "" in the namespace "team-a"`,
		registry.CallerFacingMessage(refusal))
	personal := `pods is forbidden: User "alice@example.com" cannot list resource "pods"`
	assert.Equal(t, personal, registry.CallerFacingMessage(personal), "a person's own refusal stays as it is")
	var none *access.Registry
	assert.Equal(t, refusal, none.CallerFacingMessage(refusal), "no registry: as it is")
}

func TestIdentityWidenedBy(t *testing.T) {
	shared := func(groups ...string) informer.Identity {
		return informer.Identity{Kind: informer.IdentityShared, Groups: groups}
	}
	assert.True(t, shared("dev").WidenedBy(shared("dev", "qa")))
	assert.False(t, shared("dev", "qa").WidenedBy(shared("dev")))
	assert.True(t, shared("dev").WidenedBy(informer.Identity{Kind: informer.IdentityPersonal, User: "a", Groups: []string{"dev"}}))
	assert.False(t, informer.Identity{Kind: informer.IdentityFull}.WidenedBy(shared("dev", "qa")), "full never moves")
	assert.False(t, shared("dev").WidenedBy(informer.Identity{Kind: informer.IdentityFull}), "nor to full")
}

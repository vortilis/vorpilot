// namespace_set_forwarder.go — delivery side of NamespaceSetInformer:
// the per-member forwarder, consumer registration with replay, the error
// episode contract, and synthetic Deletes when a member leaves.
//
// Object forms: the forwarder takes a member's stored compact
// object as it is (a StoredObjectHandler), and every consumer gets its own
// form of it through the event bridge's delivery functions — the compact
// object for a subscription, a typed pod for a metrics aggregator, a decoded
// copy for the rest — as from an ordinary informer. The replay at registration
// and a member's retraction read the members' raw stored objects, never a
// decoded list.
//
// Lock rules (see namespace_set.go): fwdMu is taken by forwarders, consumer
// registration, retraction and episode updates; it may be followed by
// membersMu.RLock, never the reverse. No member method is ever called under
// fwdMu — a revive holds the member's locks while it waits for in-flight
// forwarder calls — so cache snapshots are taken before fwdMu.
// A consumer's decode runs under fwdMu, as its own delivery does.
package informer

import (
	"fmt"
	"sync/atomic"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/cache"

	"vortilis.com/vorpilot/internal/observability/ops"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// setRegistration is a consumer's registration on a NamespaceSetInformer.
type setRegistration struct{ set *NamespaceSetInformer }

// HasSynced reports the set's sync state (cache.ResourceEventHandlerRegistration).
func (r *setRegistration) HasSynced() bool { return r.set.HasSynced() }

// HasSyncedChecker is done at the set's first sync: registration replays the
// members' objects before it returns, so nothing is left to deliver.
func (r *setRegistration) HasSyncedChecker() cache.DoneChecker { return r.set.synced }

// AddEventHandlerWithRegistration registers a consumer. Like a handler added to
// a running informer, it first receives every object the members hold as Add;
// an ErrorAware consumer registered during an error episode gets a catch-up
// OnError.
func (s *NamespaceSetInformer) AddEventHandlerWithRegistration(handler EventHandler) (cache.ResourceEventHandlerRegistration, error) {
	if s.closed.Load() {
		return nil, fmt.Errorf("namespace set for %s/%s is closed", s.opts.ClusterName, s.opts.ResourceType)
	}
	snapshot := s.snapshotMembers()
	consumer := setConsumer{handler: handler}
	if decliner, ok := handler.(ResyncDecliner); ok {
		consumer.declinesResync = decliner.DeclinesResync()
	}

	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	reg := &setRegistration{set: s}
	s.consumers[reg] = consumer
	for _, entry := range snapshot {
		if entry.member.detached {
			continue
		}
		// One object at a time: a typed or decoded consumer never holds the
		// whole replay decoded.
		for _, object := range entry.objects {
			if object.identified {
				entry.member.sent[object.key] = object.ref
			}
			deliverAdd(handler, object.stored, entry.member.perf)
		}
	}
	if s.inError.Load() {
		if errorAware, ok := handler.(ErrorAwareEventHandler); ok {
			safeCall(s.logger, "catch-up OnError", func() { errorAware.OnError(s.lastErr) })
		}
	}
	return reg, nil
}

// RemoveEventHandler detaches a consumer.
func (s *NamespaceSetInformer) RemoveEventHandler(registration cache.ResourceEventHandlerRegistration) error {
	reg, ok := registration.(*setRegistration)
	if !ok || reg == nil {
		return nil
	}
	s.fwdMu.Lock()
	delete(s.consumers, reg)
	s.fwdMu.Unlock()
	return nil
}

type memberSnapshot struct {
	member  *setMember
	objects []snapshotObject
}

// snapshotObject is one stored object of a member with the identity its
// synthetic Delete needs — read from the stored object, which keeps its type
// (a typed pod decoded from protobuf has none).
type snapshotObject struct {
	stored     interface{}
	key        string
	ref        sentRef
	identified bool
}

// snapshotMembers takes every member's stored objects as they are — outside
// fwdMu, decoding nothing.
func (s *NamespaceSetInformer) snapshotMembers() []memberSnapshot {
	s.membersMu.RLock()
	members := make([]*setMember, 0, len(s.members))
	for _, member := range s.members {
		members = append(members, member)
	}
	s.membersMu.RUnlock()
	out := make([]memberSnapshot, 0, len(members))
	for _, member := range members {
		stored := member.mi.storeList()
		objects := make([]snapshotObject, 0, len(stored))
		for _, obj := range stored {
			key, ref, ok := sentRefOf(obj)
			objects = append(objects, snapshotObject{stored: obj, key: key, ref: ref, identified: ok})
		}
		out = append(out, memberSnapshot{member: member, objects: objects})
	}
	return out
}

// deliverDeleteToAll hands every consumer its form of member's deleted obj —
// a stored object or a synthetic tombstone. Under fwdMu.
func (s *NamespaceSetInformer) deliverDeleteToAll(member *setMember, obj interface{}) {
	for _, consumer := range s.consumers {
		deliverDelete(consumer.handler, obj, member.perf)
	}
}

// memberForwarder relays one member's events to the set's consumers.
type memberForwarder struct {
	set    *NamespaceSetInformer
	member *setMember
	// replaying: inside the registration call, whose error catch-up reports a
	// refusal older than this attach.
	replaying atomic.Bool
}

// WantsStoredObjects: the forwarder takes a member's compact object
// undecoded; each consumer gets its own form of it. It never writes
// to the object and reads only its metadata (sentRefOf).
func (f *memberForwarder) WantsStoredObjects() {}

// open takes fwdMu when the member still delivers; the caller unlocks.
func (f *memberForwarder) open() bool {
	if f.set.closed.Load() {
		return false
	}
	f.set.fwdMu.Lock()
	if f.member.detached || f.set.closed.Load() {
		f.set.fwdMu.Unlock()
		return false
	}
	return true
}

func (f *memberForwarder) OnAdd(obj interface{}) {
	if !f.open() {
		return
	}
	defer f.set.fwdMu.Unlock()
	if key, ref, ok := sentRefOf(obj); ok {
		f.member.sent[key] = ref
	}
	for _, consumer := range f.set.consumers {
		deliverAdd(consumer.handler, obj, f.member.perf)
	}
}

// OnUpdate: a periodic resync — the same stored object as old and new, with
// the compact cache — skips the consumers that decline it, as their own
// informer would. With the compact cache off, or a relist's Replaced, they get
// an update that changes nothing (the ResyncDecliner contract); a real update
// never carries one pointer.
func (f *memberForwarder) OnUpdate(oldObj, newObj interface{}) {
	if !f.open() {
		return
	}
	defer f.set.fwdMu.Unlock()
	if key, ref, ok := sentRefOf(newObj); ok {
		f.member.sent[key] = ref
	}
	resync := oldObj == newObj
	for _, consumer := range f.set.consumers {
		if resync && consumer.declinesResync {
			continue
		}
		deliverUpdate(consumer.handler, oldObj, newObj, f.member.perf)
	}
}

func (f *memberForwarder) OnDelete(obj interface{}) {
	if !f.open() {
		return
	}
	defer f.set.fwdMu.Unlock()
	inner := obj
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		delete(f.member.sent, tombstone.Key)
		inner = tombstone.Obj
	}
	if key, _, ok := sentRefOf(inner); ok {
		delete(f.member.sent, key)
	}
	f.set.deliverDeleteToAll(f.member, obj)
}

// OnError: RBAC refusal excludes the member quietly; anything else joins the
// set's error episode.
func (f *memberForwarder) OnError(err error) {
	if apierrors.IsForbidden(err) {
		f.refuse()
		return
	}
	if !f.open() {
		return
	}
	defer f.set.fwdMu.Unlock()
	f.member.inError = true
	f.set.lastErr = err
	f.set.updateEpisode()
}

// OnRetrying: a refusal that follows an earlier error still excludes the member;
// otherwise retries are relayed while the set is in its episode.
func (f *memberForwarder) OnRetrying(err error) {
	if apierrors.IsForbidden(err) {
		f.refuse()
		return
	}
	if !f.open() {
		return
	}
	defer f.set.fwdMu.Unlock()
	f.member.inError = true
	f.set.lastErr = err
	if !f.set.inError.Load() {
		return
	}
	for _, consumer := range f.set.consumers {
		if retryAware, ok := consumer.handler.(RetryAwareEventHandler); ok {
			safeCall(f.set.logger, "OnRetrying", func() { retryAware.OnRetrying(err) })
		}
	}
}

func (f *memberForwarder) OnRecovery() {
	if !f.open() {
		return
	}
	defer f.set.fwdMu.Unlock()
	f.member.inError = false
	if f.member.waiting {
		f.member.denied = false
		f.member.waiting = false
	}
	f.set.updateEpisode()
}

// refuse marks the member denied and queues its removal on run — the removal
// that also pins the refusal in the access scope (OnForbidden). Except for the
// registration's catch-up: the informer is shared, and a refusal another
// holder got before this attach says nothing about rights granted since (a
// binding given back). Such a member waits, out of the error episode, for the
// informer to recover or to refuse again — then it is removed as usual.
func (f *memberForwarder) refuse() {
	if !f.open() {
		return
	}
	if f.replaying.Load() {
		f.member.denied = true
		f.member.waiting = true
		f.set.updateEpisode()
		f.set.fwdMu.Unlock()
		return
	}
	already := f.member.denied && !f.member.waiting
	f.member.denied = true
	f.member.waiting = false
	f.set.updateEpisode()
	f.set.fwdMu.Unlock()
	if !already {
		f.set.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
			"informer": f.member.mi.GetKey(),
		}).Info("Namespace set: RBAC refused this namespace, excluding it")
		f.set.exclude(f.member.namespace)
	}
}

// updateEpisode (under fwdMu) moves the set in or out of its error episode:
// in error while every active member is, or while no member could be acquired.
func (s *NamespaceSetInformer) updateEpisode() {
	active, failing := s.countActive()
	shouldErr := (active > 0 && failing == active) || (active == 0 && s.acquireErr != nil)
	if shouldErr == s.inError.Load() {
		return
	}
	s.inError.Store(shouldErr)
	if !shouldErr {
		s.forEachErrorAware("OnRecovery", func(handler ErrorAwareEventHandler) { handler.OnRecovery() })
		return
	}
	cause := s.lastErr
	if cause == nil {
		cause = s.acquireErr
	}
	s.forEachErrorAware("OnError", func(handler ErrorAwareEventHandler) { handler.OnError(cause) })
}

// countActive counts the members still delivering and those of them in error.
func (s *NamespaceSetInformer) countActive() (active, failing int) {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	for _, member := range s.members {
		if member.detached || member.denied {
			continue
		}
		active++
		if member.inError {
			failing++
		}
	}
	return active, failing
}

// forEachErrorAware calls every ErrorAware consumer (under fwdMu), recovering
// a consumer panic.
func (s *NamespaceSetInformer) forEachErrorAware(what string, call func(ErrorAwareEventHandler)) {
	for _, consumer := range s.consumers {
		if errorAware, ok := consumer.handler.(ErrorAwareEventHandler); ok {
			safeCall(s.logger, what, func() { call(errorAware) })
		}
	}
}

// recordAcquisition (run) records whether the wanted members could be acquired
// at all: none attached and at least one failure is the set's own error.
func (s *NamespaceSetInformer) recordAcquisition(attached int, firstErr error) {
	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	if attached == 0 && firstErr != nil {
		s.acquireErr = firstErr
		s.lastErr = firstErr
	} else {
		s.acquireErr = nil
	}
	s.updateEpisode()
}

// retractMember (run) stops member's delivery and sends a Delete for every
// object it delivered or holds (sent ∪ cache). A cached object
// goes out whole — the last state, as an informer's own Delete carries it, so
// consumers that read the spec (the namespace metrics aggregator) can account
// for it; one delivered but no longer cached goes out as a tombstone. The
// stored objects are read before fwdMu, as they are; each consumer gets its
// own form of them.
func (s *NamespaceSetInformer) retractMember(member *setMember) {
	deleted := make(map[string]interface{})
	for _, obj := range member.mi.storeList() {
		if key, _, ok := sentRefOf(obj); ok {
			deleted[key] = obj
		}
	}

	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	member.detached = true
	for key, ref := range member.sent {
		if _, cached := deleted[key]; !cached {
			deleted[key] = ref.tombstone()
		}
	}
	member.sent = nil
	for _, obj := range deleted {
		s.deliverDeleteToAll(member, obj)
	}
	s.updateEpisode()
}

// sentRefOf extracts the identity a synthetic Delete needs from a stored
// object — compact or Unstructured — through its metadata and type, decoding
// nothing.
func sentRefOf(obj interface{}) (string, sentRef, bool) {
	if u, isUnstructured := obj.(*unstructured.Unstructured); isUnstructured && u == nil {
		return "", sentRef{}, false
	}
	typed, ok := obj.(runtime.Object)
	if !ok {
		return "", sentRef{}, false
	}
	accessor, err := meta.Accessor(obj)
	if err != nil || accessor.GetName() == "" {
		return "", sentRef{}, false
	}
	gvk := typed.GetObjectKind().GroupVersionKind()
	ref := sentRef{
		apiVersion: gvk.GroupVersion().String(), kind: gvk.Kind,
		namespace: accessor.GetNamespace(), name: accessor.GetName(),
		uid: string(accessor.GetUID()), resourceVersion: accessor.GetResourceVersion(),
	}
	return ref.namespace + "/" + ref.name, ref, true
}

// tombstone is the minimal object a consumer's OnDelete identifies a row by —
// the shape of the subscription's own prune tombstone (manager_bulk.go).
func (r sentRef) tombstone() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": r.apiVersion,
		"kind":       r.kind,
		"metadata": map[string]interface{}{
			"uid": r.uid, "namespace": r.namespace, "name": r.name,
			"resourceVersion": r.resourceVersion,
		},
	}}
}

// safeCall runs a consumer error callback, logging a panic instead of
// propagating it into a member's dispatch (as broadcastError does).
func safeCall(logger *logpkg.Logger, what string, call func()) {
	defer func() {
		if recovered := recover(); recovered != nil {
			ops.CountRecoveredPanic("namespace_set_consumer")
			logger.TypedError(logpkg.LogTypeInformer, fmt.Sprintf("Namespace set consumer panicked in %s: %v", what, recovered))
		}
	}()
	call()
}

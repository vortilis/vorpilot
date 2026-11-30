// namespace_source.go — NamespaceListSource: the namespaces
// stream of a user who may not list namespaces across the cluster. It
// serves the scope's accessible namespaces as Namespace objects — the object
// the user may GET, or a name-only stub — so the namespace selector reads the
// same stream it always did.
//
// A stub carries a deterministic synthetic UID and a constant numeric
// resourceVersion: rows are keyed by UID, and dedup drops an event whose
// resourceVersion does not parse; a stub never changes, so a
// constant keeps re-evaluations silent. A stub turning into the real object,
// or back, is a Delete of one and an Add of the other.
package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/cache"

	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// NamespaceListSource — see the file comment. It has no goroutine of its own:
// scope notifications drive it.
type NamespaceListSource struct {
	scope     *Scope
	clusterID string
	// user, groups: the caller it serves, so a re-read after a notification
	// sees that caller's personal layer; empty in a registry of Scout's own
	// credential.
	user   string
	groups []string

	// mu guards objects (reads).
	mu      sync.RWMutex
	objects map[string]*unstructured.Unstructured

	// fwdMu serializes delivery and guards consumers.
	fwdMu     sync.Mutex
	consumers map[*listRegistration]informer.EventHandler

	// onNamesChanged: called after a refresh that changed the served names.
	onNamesChanged atomic.Pointer[func()]

	cancelScope func()
	closed      atomic.Bool
}

type listRegistration struct{ source *NamespaceListSource }

// HasSynced: the first evaluation is applied at construction.
func (r *listRegistration) HasSynced() bool { return true }

func (r *listRegistration) HasSyncedChecker() cache.DoneChecker {
	return informer.SyncedChecker("namespace list " + r.source.clusterID)
}

var _ informer.Source = (*NamespaceListSource)(nil)

// NewNamespaceListSource evaluates the scope as the caller in ctx sees it and
// starts following it for that caller.
func NewNamespaceListSource(ctx context.Context, scope *Scope) (*NamespaceListSource, error) {
	view, err := scope.View(ctx)
	if err != nil {
		return nil, err
	}
	source := &NamespaceListSource{
		scope: scope, clusterID: scope.clusterID,
		user: identity.UserFromContext(ctx), groups: append([]string(nil), identity.GroupsFromContext(ctx)...),
		objects:   namespaceObjects(scope.clusterID, view),
		consumers: make(map[*listRegistration]informer.EventHandler),
	}
	source.cancelScope = scope.SubscribeAs(source.callerContext(context.Background()), func() { source.refresh() })
	return source, nil
}

// callerContext is ctx with the identity of the caller the source serves —
// rebuilt from its user and groups, never the stream's context, which ends
// with the call (as namespace_set.go's memberCtx).
func (s *NamespaceListSource) callerContext(ctx context.Context) context.Context {
	if s.user == "" {
		return ctx
	}
	return identity.ContextWithIdentity(identity.ContextWithoutIdentity(ctx), s.user, append([]string{}, s.groups...))
}

// Close stops following the scope; idempotent.
func (s *NamespaceListSource) Close() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	s.cancelScope()
	s.fwdMu.Lock()
	s.consumers = make(map[*listRegistration]informer.EventHandler)
	s.fwdMu.Unlock()
}

// OnNamesChanged sets fn to be called after a scope change added or removed
// namespaces, once their events were handed to the consumers (the
// subscription tells the client its new source; on the wire that message may
// arrive before the rows, which go through the subscription's event queue).
// It runs on the scope notification goroutine that runs refresh, outside the
// source's locks: a slow call holds no lock but delays this list's next
// refresh. It may read Names. A new call replaces the previous fn.
func (s *NamespaceListSource) OnNamesChanged(fn func()) {
	s.onNamesChanged.Store(&fn)
}

// Names returns the namespaces served, sorted.
func (s *NamespaceListSource) Names() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := make([]string, 0, len(s.objects))
	for name := range s.objects {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (s *NamespaceListSource) HasSynced() bool { return true }
func (s *NamespaceListSource) IsInError() bool { return false }

// AddEventHandlerWithRegistration replays the current namespaces as Add.
func (s *NamespaceListSource) AddEventHandlerWithRegistration(handler informer.EventHandler) (cache.ResourceEventHandlerRegistration, error) {
	if s.closed.Load() {
		return nil, fmt.Errorf("namespace list of %s is closed", s.clusterID)
	}
	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	reg := &listRegistration{source: s}
	s.consumers[reg] = handler
	for _, obj := range s.ListCachedObjects() {
		handler.OnAdd(obj)
	}
	return reg, nil
}

func (s *NamespaceListSource) RemoveEventHandler(registration cache.ResourceEventHandlerRegistration) error {
	if reg, ok := registration.(*listRegistration); ok {
		s.fwdMu.Lock()
		delete(s.consumers, reg)
		s.fwdMu.Unlock()
	}
	return nil
}

func (s *NamespaceListSource) ListCachedObjects() []interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]interface{}, 0, len(s.objects))
	for _, obj := range s.objects {
		out = append(out, obj.DeepCopy())
	}
	return out
}

// GetCachedObject: the key of a cluster-scoped object is its name. A copy,
// owned by the caller (the informer.Source contract).
func (s *NamespaceListSource) GetCachedObject(key string) (interface{}, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	obj, ok := s.objects[key]
	if !ok {
		return nil, false
	}
	return obj.DeepCopy(), true
}

// Exists reports whether key is listed, copying nothing.
func (s *NamespaceListSource) Exists(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.objects[key]
	return ok
}

func (s *NamespaceListSource) GetCachedFieldByKey(key string, fields ...string) (any, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	obj, ok := s.objects[key]
	if !ok {
		return nil, false, nil
	}
	return unstructured.NestedFieldCopy(obj.Object, fields...)
}

// refresh re-reads the scope and delivers the difference (scope notification
// goroutine).
func (s *NamespaceListSource) refresh() {
	if s.closed.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(s.callerContext(context.Background()), s.scope.registry.cfg.EvaluationTimeout)
	defer cancel()
	view, err := s.scope.View(ctx)
	if err != nil {
		return
	}
	next := namespaceObjects(s.clusterID, view)

	if !s.apply(next) {
		return
	}
	if fn := s.onNamesChanged.Load(); fn != nil && !s.closed.Load() {
		(*fn)()
	}
}

// apply swaps in next and delivers the difference; it reports whether
// namespaces were added or removed.
func (s *NamespaceListSource) apply(next map[string]*unstructured.Unstructured) bool {
	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	if s.closed.Load() {
		return false
	}
	s.mu.Lock()
	previous := s.objects
	s.objects = next
	s.mu.Unlock()
	namesChanged := false
	for name, old := range previous {
		current, kept := next[name]
		switch {
		case !kept:
			namesChanged = true
			s.deliver(func(h informer.EventHandler) { h.OnDelete(old.DeepCopy()) })
		case current.GetUID() != old.GetUID():
			s.deliver(func(h informer.EventHandler) { h.OnDelete(old.DeepCopy()) })
			s.deliver(func(h informer.EventHandler) { h.OnAdd(current.DeepCopy()) })
		case current.GetResourceVersion() != old.GetResourceVersion():
			s.deliver(func(h informer.EventHandler) { h.OnUpdate(old.DeepCopy(), current.DeepCopy()) })
		}
	}
	for name, current := range next {
		if _, existed := previous[name]; !existed {
			namesChanged = true
			s.deliver(func(h informer.EventHandler) { h.OnAdd(current.DeepCopy()) })
		}
	}
	return namesChanged
}

func (s *NamespaceListSource) deliver(call func(informer.EventHandler)) {
	for _, handler := range s.consumers {
		call(handler)
	}
}

// namespaceObjects builds the served objects: accessible namespaces only.
func namespaceObjects(clusterID string, view View) map[string]*unstructured.Unstructured {
	out := make(map[string]*unstructured.Unstructured)
	for _, ns := range view.Namespaces {
		if ns.State != StateAccessible {
			continue
		}
		if ns.Object != nil {
			out[ns.Name] = ns.Object.DeepCopy()
			continue
		}
		out[ns.Name] = namespaceStub(clusterID, ns.Name)
	}
	return out
}

// stubResourceVersion is every stub's resourceVersion: numeric, constant.
const stubResourceVersion = "1"

// namespaceStub is a Namespace with only a name, a synthetic UID and a numeric
// resourceVersion — no labels: the user may not read the object.
func namespaceStub(clusterID, name string) *unstructured.Unstructured {
	sum := sha256.Sum256([]byte(clusterID + "/" + name))
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "Namespace",
		"metadata": map[string]interface{}{
			"name":            name,
			"uid":             "vorp-ns-stub-" + hex.EncodeToString(sum[:16]),
			"resourceVersion": stubResourceVersion,
		},
	}}
}

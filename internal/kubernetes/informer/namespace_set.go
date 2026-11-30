// namespace_set.go — NamespaceSetInformer: one Source over a set of
// namespaces, for a caller whose RBAC refuses the resource cluster-wide. Every
// member is an ordinary pooled per-namespace ManagedInformer acquired with the
// caller's identity, so the API server authorizes each read and members are
// shared with every other consumer of the same key.
//
// Concurrency model:
//   - one goroutine (run) is the only code that calls the pool or a member:
//     GetOrCreate, AddEventHandlerWithRegistration, RemoveEventHandler,
//     ReleaseInformer, and the hooks. It takes operations from a lossless queue
//     (setNamespaces collapses to the latest, exclude/close never drop);
//   - member forwarders (namespace_set_forwarder.go) take fwdMu, update member
//     state and call consumers; they never call the pool or a member, so they
//     may run under a member's handlersMutex or reviveMu;
//   - reads take membersMu only, never fwdMu: a consumer callback running under
//     fwdMu may read this source;
//   - Close is non-blocking: it stops delivery at once (closed flag) and run
//     releases everything asynchronously; Done reports completion.
package informer

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/tools/cache"

	"vortilis.com/vorpilot/internal/identity"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// DefaultMaxNamespaceSetMembers caps the members of one NamespaceSetInformer:
// each is a watch of its own (memory-efficiency priority). The same default
// as config.AccessScopeConfig.MaxNamespaces.
const DefaultMaxNamespaceSetMembers = 50

// NamespaceSetHooks connect a set to the layers above the informer package
// without importing them. Each runs on the set's run goroutine with
// no set lock held; nil hooks are skipped.
type NamespaceSetHooks struct {
	// OnMemberAttached — a member started serving namespace.
	OnMemberAttached func(namespace string)
	// OnMemberDetached — a member stopped serving namespace (removed, refused,
	// or the set closed).
	OnMemberDetached func(namespace string)
	// OnForbidden — RBAC refused the resource in namespace; the member is gone.
	OnForbidden func(namespace string)
}

// NamespaceSetOptions describe a NamespaceSetInformer.
type NamespaceSetOptions struct {
	ClusterName  string
	ResourceType string
	// IdentityFor, when set, is the identity a member of namespace reads as
	// (the groups bindings name differ per namespace); without it members read
	// as Scout's own credential. The caller's
	// context still answers the visibility gate. Called on the run goroutine
	// at every acquisition, so it reflects the bindings of that moment. An
	// error fails that member's acquisition — never a guessed identity.
	IdentityFor func(namespace string) (Identity, error)
	// MaxMembers caps the set; 0 means DefaultMaxNamespaceSetMembers.
	MaxMembers int
	Hooks      NamespaceSetHooks
}

// NamespaceSetInformer serves one resource type from a set of namespaces.
type NamespaceSetInformer struct {
	pool *InformerPool
	opts NamespaceSetOptions
	// identity of the acquiring caller, rebuilt into a context for every later
	// member acquisition: never the request context itself.
	identityUser   string
	identityGroups []string
	logger         *logpkg.Logger

	// membersMu guards members and initialized — the snapshot reads use.
	membersMu   sync.RWMutex
	members     map[string]*setMember
	initialized bool

	// fwdMu serializes delivery to consumers and guards member delivery state,
	// consumers and the error episode.
	fwdMu      sync.Mutex
	consumers  map[*setRegistration]setConsumer
	acquireErr error // initial acquisition failed for every namespace
	lastErr    error
	inError    atomic.Bool

	closed atomic.Bool
	done   chan struct{}
	// synced: the registrations' HasSyncedChecker — done at the set's first sync.
	synced *pollingChecker

	opsMu      sync.Mutex
	pendingSet *[]string
	pendingOut map[string]struct{}
	wake       chan struct{}
	// Rekey (namespace_set_rekey.go). Under opsMu: a requested
	// rekey and the candidates their waiters reported. run only: namespaces
	// with a candidate in flight and the retries of each.
	pendingRekey  bool
	reported      []*candidate
	tornDown      bool
	rekeying      map[string]bool
	rekeyAttempts map[string]int
}

// setConsumer is a registered consumer and what it asked for at registration.
type setConsumer struct {
	handler EventHandler
	// declinesResync: asked once, as client-go asks a handler's options
	// (handler_options.go) — the forwarder skips the resync for it.
	declinesResync bool
}

// setMember is one namespace's pooled informer and its delivery state.
type setMember struct {
	namespace string
	mi        *ManagedInformer
	// perf: mi's counters, taken when the member is built — before it is
	// published — so delivery under fwdMu calls no member method.
	perf *informerPerf
	// identity the member was acquired with (zero without IdentityFor).
	identity Identity
	reg      cache.ResourceEventHandlerRegistration

	// Under the set's fwdMu.
	detached bool
	denied   bool
	// waiting: denied only by the catch-up of a refusal older than this
	// attach (memberForwarder.refuse) — kept attached, out of the error
	// episode, until the informer recovers or refuses anew.
	waiting bool
	inError bool
	sent    map[string]sentRef
}

// sentRef is what a synthetic Delete needs about an object delivered from a member.
type sentRef struct {
	apiVersion, kind, namespace, name, uid, resourceVersion string
}

var _ Source = (*NamespaceSetInformer)(nil)

// AcquireNamespaceSet creates a NamespaceSetInformer over namespaces. ctx is the
// caller's: its identity answers the visibility gate for every member, which
// reads as IdentityFor's identity or Scout's own credential. Invalid names are
// refused here — before they reach a pool key, a request or a log. The members
// are acquired asynchronously; HasSynced stays false until the first set is
// applied.
func (p *InformerPool) AcquireNamespaceSet(
	ctx context.Context,
	opts NamespaceSetOptions,
	namespaces []string,
) (*NamespaceSetInformer, error) {
	if opts.MaxMembers <= 0 {
		opts.MaxMembers = DefaultMaxNamespaceSetMembers
	}
	normalized, err := NormalizeNamespaceSet(namespaces, opts.MaxMembers)
	if err != nil {
		return nil, err
	}
	set := &NamespaceSetInformer{
		pool:           p,
		opts:           opts,
		identityUser:   identity.UserFromContext(ctx),
		identityGroups: append([]string(nil), identity.GroupsFromContext(ctx)...),
		logger:         p.logger,
		members:        make(map[string]*setMember),
		consumers:      make(map[*setRegistration]setConsumer),
		done:           make(chan struct{}),
		pendingOut:     make(map[string]struct{}),
		wake:           make(chan struct{}, 1),
		rekeying:       make(map[string]bool),
		rekeyAttempts:  make(map[string]int),
	}
	set.synced = newPollingChecker(
		fmt.Sprintf("namespace set %s/%s", opts.ClusterName, opts.ResourceType), set.HasSynced, set.done)
	p.namespaceSets.Store(set, struct{}{})
	set.SetNamespaces(normalized)
	go set.run()
	return set, nil
}

// NormalizeNamespaceSet validates names as DNS-1123 labels, drops duplicates,
// sorts, and refuses more than maxMembers.
func NormalizeNamespaceSet(namespaces []string, maxMembers int) ([]string, error) {
	seen := make(map[string]struct{}, len(namespaces))
	out := make([]string, 0, len(namespaces))
	for _, namespace := range namespaces {
		if errs := validation.IsDNS1123Label(namespace); len(errs) > 0 {
			return nil, fmt.Errorf("invalid namespace %q: %s", namespace, strings.Join(errs, "; "))
		}
		if _, dup := seen[namespace]; dup {
			continue
		}
		seen[namespace] = struct{}{}
		out = append(out, namespace)
	}
	if maxMembers > 0 && len(out) > maxMembers {
		return nil, fmt.Errorf("namespace set of %d exceeds the limit of %d", len(out), maxMembers)
	}
	sort.Strings(out)
	return out, nil
}

// SetNamespaces replaces the set. Names must already be normalized; the
// change applies asynchronously: new members replay their objects as Add,
// removed ones produce Delete for what they delivered.
func (s *NamespaceSetInformer) SetNamespaces(namespaces []string) {
	next := append([]string(nil), namespaces...)
	s.opsMu.Lock()
	s.pendingSet = &next
	s.opsMu.Unlock()
	s.signal()
}

// Namespaces returns the namespaces currently served, sorted.
func (s *NamespaceSetInformer) Namespaces() []string {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	out := make([]string, 0, len(s.members))
	for namespace := range s.members {
		out = append(out, namespace)
	}
	sort.Strings(out)
	return out
}

// Close stops delivery at once and releases every member asynchronously.
// Idempotent; safe from any goroutine, including a consumer callback.
func (s *NamespaceSetInformer) Close() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	s.signal()
}

// Done is closed once Close finished releasing members.
func (s *NamespaceSetInformer) Done() <-chan struct{} { return s.done }

func (s *NamespaceSetInformer) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// exclude queues the removal of a refused member (never dropped).
func (s *NamespaceSetInformer) exclude(namespace string) {
	s.opsMu.Lock()
	s.pendingOut[namespace] = struct{}{}
	s.opsMu.Unlock()
	s.signal()
}

// --- Source: reads take membersMu only ---

// HasSynced: the first set is applied and every member listed or is in error.
func (s *NamespaceSetInformer) HasSynced() bool {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	if !s.initialized {
		return false
	}
	for _, member := range s.members {
		if !member.mi.HasSynced() && !member.mi.IsInError() {
			return false
		}
	}
	return true
}

// IsInError: every active member is in error, or no member could be acquired.
func (s *NamespaceSetInformer) IsInError() bool { return s.inError.Load() }

// ListCachedObjects returns deep copies from every member.
func (s *NamespaceSetInformer) ListCachedObjects() []interface{} {
	// Members are copied under membersMu, decoded after it is released.
	var out []interface{}
	for _, member := range s.memberSnapshot("") {
		out = append(out, member.ListCachedObjects()...)
	}
	return out
}

// memberFor routes "namespace/name" to its member; a key without a namespace
// belongs to no member.
func (s *NamespaceSetInformer) memberFor(key string) *ManagedInformer {
	namespace, _, found := strings.Cut(key, "/")
	if !found {
		return nil
	}
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	if member := s.members[namespace]; member != nil {
		return member.mi
	}
	return nil
}

// GetCachedObject returns a copy of the cached object at key (Source contract).
func (s *NamespaceSetInformer) GetCachedObject(key string) (interface{}, bool) {
	if mi := s.memberFor(key); mi != nil {
		return mi.GetCachedObject(key)
	}
	return nil, false
}

// Exists asks the member serving key's namespace.
func (s *NamespaceSetInformer) Exists(key string) bool {
	if mi := s.memberFor(key); mi != nil {
		return mi.Exists(key)
	}
	return false
}

// GetCachedFieldByKey deep-copies one field of the object at key.
func (s *NamespaceSetInformer) GetCachedFieldByKey(key string, fields ...string) (any, bool, error) {
	if mi := s.memberFor(key); mi != nil {
		return mi.GetCachedFieldByKey(key, fields...)
	}
	return nil, false, nil
}

// --- run: the only caller of the pool and of members ---

func (s *NamespaceSetInformer) run() {
	defer close(s.done)
	defer s.pool.namespaceSets.Delete(s)
	for {
		select {
		case <-s.wake:
		case <-s.pool.ctx.Done():
			s.closed.Store(true)
		}
		if s.closed.Load() {
			s.teardown()
			return
		}
		set, out := s.takeOps()
		for _, namespace := range out {
			s.detach(namespace, true)
		}
		if set != nil {
			s.reconcile(*set)
		}
		s.runRekey()
	}
}

func (s *NamespaceSetInformer) takeOps() (*[]string, []string) {
	s.opsMu.Lock()
	defer s.opsMu.Unlock()
	set := s.pendingSet
	s.pendingSet = nil
	out := make([]string, 0, len(s.pendingOut))
	for namespace := range s.pendingOut {
		out = append(out, namespace)
	}
	s.pendingOut = make(map[string]struct{})
	sort.Strings(out)
	return set, out
}

func (s *NamespaceSetInformer) memberCtx() context.Context {
	ctx := identity.ContextWithoutIdentity(context.Background())
	if s.identityUser == "" {
		return ctx
	}
	return identity.ContextWithIdentity(ctx, s.identityUser, s.identityGroups)
}

// reconcile attaches the namespaces missing from the set and detaches the
// ones no longer wanted.
func (s *NamespaceSetInformer) reconcile(wanted []string) {
	want := make(map[string]struct{}, len(wanted))
	for _, namespace := range wanted {
		want[namespace] = struct{}{}
	}
	for _, namespace := range s.Namespaces() {
		if _, keep := want[namespace]; !keep {
			s.detach(namespace, false)
		}
	}
	var firstErr error
	attached := 0
	for _, namespace := range wanted {
		if s.closed.Load() {
			return
		}
		if s.hasMember(namespace) {
			attached++
			continue
		}
		if err := s.attach(namespace); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		attached++
	}
	s.recordAcquisition(attached, firstErr)
	s.membersMu.Lock()
	s.initialized = true
	s.membersMu.Unlock()
}

func (s *NamespaceSetInformer) hasMember(namespace string) bool {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return s.members[namespace] != nil
}

// acquireMember takes namespace's pooled informer: with the identity
// IdentityFor chooses, or Scout's own (zero identity).
func (s *NamespaceSetInformer) acquireMember(namespace string) (*ManagedInformer, Identity, error) {
	if s.opts.IdentityFor != nil {
		id, err := s.opts.IdentityFor(namespace)
		if err != nil {
			return nil, Identity{}, err
		}
		mi, err := s.pool.GetOrCreateAs(s.memberCtx(), s.opts.ClusterName, s.opts.ResourceType, namespace, id)
		return mi, id, err
	}
	mi, err := s.pool.GetOrCreate(s.memberCtx(), s.opts.ClusterName, s.opts.ResourceType, namespace)
	return mi, Identity{}, err
}

// attach acquires namespace's informer and registers its forwarder.
func (s *NamespaceSetInformer) attach(namespace string) error {
	mi, identity, err := s.acquireMember(namespace)
	if err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
			"cluster": s.opts.ClusterName, "resourceType": s.opts.ResourceType, "error": err.Error(),
		}).Warn("Namespace set: member acquisition failed")
		return err
	}
	member := &setMember{namespace: namespace, mi: mi, perf: mi.perfCounters(), identity: identity, sent: make(map[string]sentRef)}
	s.membersMu.Lock()
	s.members[namespace] = member
	s.membersMu.Unlock()

	// The registration replays the informer's current error synchronously;
	// the forwarder tells that catch-up from a refusal of its own.
	forwarder := &memberForwarder{set: s, member: member}
	forwarder.replaying.Store(true)
	reg, err := mi.AddEventHandlerWithRegistration(forwarder)
	forwarder.replaying.Store(false)
	if err != nil {
		s.membersMu.Lock()
		delete(s.members, namespace)
		s.membersMu.Unlock()
		_ = s.pool.ReleaseInformer(mi)
		return fmt.Errorf("register namespace set member: %w", err)
	}
	member.reg = reg
	if hook := s.opts.Hooks.OnMemberAttached; hook != nil {
		hook(namespace)
	}
	return nil
}

// detach removes namespace's member: no more delivery from it, a synthetic
// Delete for everything it delivered or holds, then the registration and the
// reference go. refused marks an RBAC exclusion.
func (s *NamespaceSetInformer) detach(namespace string, refused bool) {
	s.membersMu.Lock()
	member := s.members[namespace]
	delete(s.members, namespace)
	s.membersMu.Unlock()
	if member == nil {
		return
	}
	s.retractMember(member)
	s.releaseMember(member)
	if refused {
		if hook := s.opts.Hooks.OnForbidden; hook != nil {
			hook(namespace)
		}
	}
}

// releaseMember drops the registration and the pool reference of member.
func (s *NamespaceSetInformer) releaseMember(member *setMember) {
	if member.reg != nil {
		if err := member.mi.RemoveEventHandler(member.reg); err != nil {
			s.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
				"informer": member.mi.GetKey(), "error": err.Error(),
			}).Debug("Namespace set: member handler removal failed")
		}
	}
	if err := s.pool.ReleaseInformer(member.mi); err != nil {
		s.logger.TypedWithFields(logpkg.LogTypeInformer, map[string]any{
			"informer": member.mi.GetKey(), "error": err.Error(),
		}).Debug("Namespace set: member release found no entry")
	}
	if hook := s.opts.Hooks.OnMemberDetached; hook != nil {
		hook(member.namespace)
	}
}

// teardown releases every member without synthetic Deletes: the consumers are
// going away.
func (s *NamespaceSetInformer) teardown() {
	s.membersMu.Lock()
	members := make([]*setMember, 0, len(s.members))
	for _, member := range s.members {
		members = append(members, member)
	}
	s.members = make(map[string]*setMember)
	s.membersMu.Unlock()

	s.fwdMu.Lock()
	for _, member := range members {
		member.detached = true
	}
	s.consumers = make(map[*setRegistration]setConsumer)
	s.fwdMu.Unlock()

	for _, member := range members {
		s.releaseMember(member)
	}
	s.releaseReported()
}

// closeNamespaceSets closes every live set and waits for them within ctx.
func (p *InformerPool) closeNamespaceSets(ctx context.Context) {
	var sets []*NamespaceSetInformer
	p.namespaceSets.Range(func(key, _ any) bool {
		sets = append(sets, key.(*NamespaceSetInformer))
		return true
	})
	for _, set := range sets {
		set.Close()
	}
	for _, set := range sets {
		select {
		case <-set.Done():
		case <-ctx.Done():
			return
		}
	}
}

// registry.go — Registry: the access scopes, one per (cluster, identity), and
// the namespace hints the client registered per cluster.
// A registry of Scout's own credential: one identity, the kubeconfig user. A
// registry for callers an extension acts as: one identity per groups set
// (identity.go). A nil *Registry means "no
// limited mode" and every method is nil-safe, so paths without a registry stay
// as they were.
//
// Lifetime: a Scope lives while someone holds it (Acquire → release) and is
// removed RefreshTTL after its last reference went; its evaluation is reset
// when the cluster's credentials change (one invalidation callback per
// cluster); the cluster's scopes, hints and callback go when it leaves the
// kubeconfig (Forget, from processRemovedCluster) or its key stops being a
// remote cluster's (Forget, from the remote credential lifecycle); a remote
// cluster has no invalidation callback — the lifecycle Resets its scopes when
// the credential ends, and idle ones expire.
package access

import (
	"context"
	"errors"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

var errScopeStopped = errors.New("access scope stopped")

// invalidationCallbackID names the Registry's invalidation callback per cluster.
const invalidationCallbackID = "access_scope"

// Backend is what a Registry needs from the cluster layer.
type Backend interface {
	// HasCluster reports whether clusterID is a cluster Scout serves now (a
	// kubeconfig cluster, or a remote cluster an extension serves). Called
	// without Registry locks.
	HasCluster(clusterID string) bool
	// ClientFor returns a client acting as the caller in ctx. Only a registry
	// of Scout's own credential reviews with it; a registry for callers
	// reviews through its ReviewBackend's clients, which refuse a client that
	// does not act as the identity it reviews.
	ClientFor(ctx context.Context, clusterID string) (kubernetes.Interface, error)
	// ContextNamespace is the kubeconfig context's namespace ("default" when unset).
	ContextNamespace(clusterID string) string
	// RegisterInvalidation / UnregisterInvalidation: fn runs before the
	// cluster's caches are invalidated, under the cluster layer's own lock, so
	// they are never called with Registry locks held.
	RegisterInvalidation(clusterID, callbackID string, fn func())
	UnregisterInvalidation(clusterID, callbackID string)
}

// Config bounds the evaluation.
type Config struct {
	// MaxNamespaces caps the namespaces a NamespaceSetInformer serves (after
	// the intersection with the access map).
	MaxNamespaces int
	// MaxCandidates caps the namespaces evaluated when all may be listed.
	MaxCandidates int
	// MaxHints caps the hints one cluster may register.
	MaxHints int
	// RefreshTTL: how long an evaluation serves; refreshed while in use,
	// dropped when idle; a scope without references is removed after it.
	RefreshTTL        time.Duration
	ConcurrencyLimit  int
	SingleTimeout     time.Duration
	EvaluationTimeout time.Duration
	// RetryBackoff: the pauses before the fast retries of a partial or failed
	// evaluation, at most len of them per RefreshTTL window.
	RetryBackoff []time.Duration
	// CarryTTL: how long the last known state of a namespace whose review
	// fails may still be served; 2 × RefreshTTL when unset.
	CarryTTL time.Duration
}

// DefaultConfig is the documented default.
func DefaultConfig() Config {
	return Config{
		MaxNamespaces: 50, MaxCandidates: 500, MaxHints: 50, RefreshTTL: 5 * time.Minute,
		ConcurrencyLimit: 10, SingleTimeout: 5 * time.Second, EvaluationTimeout: 60 * time.Second,
		RetryBackoff: []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second},
	}
}

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.MaxNamespaces <= 0 {
		c.MaxNamespaces = d.MaxNamespaces
	}
	if c.MaxCandidates <= 0 {
		c.MaxCandidates = d.MaxCandidates
	}
	if c.MaxHints <= 0 {
		c.MaxHints = d.MaxHints
	}
	if c.RefreshTTL <= 0 {
		c.RefreshTTL = d.RefreshTTL
	}
	if c.ConcurrencyLimit <= 0 {
		c.ConcurrencyLimit = d.ConcurrencyLimit
	}
	if c.SingleTimeout <= 0 {
		c.SingleTimeout = d.SingleTimeout
	}
	if c.EvaluationTimeout <= 0 {
		c.EvaluationTimeout = d.EvaluationTimeout
	}
	if len(c.RetryBackoff) == 0 {
		c.RetryBackoff = d.RetryBackoff
	}
	if c.CarryTTL <= 0 {
		c.CarryTTL = 2 * c.RefreshTTL
	}
	return c
}

// scopeKey identifies a Scope: the cluster and the identity's key.
type scopeKey struct {
	cluster  string
	identity string
}

// Registry holds the scopes and hints of one Scout.
type Registry struct {
	backend Backend
	// callers is the review side of the backend for callers; nil in a registry
	// of Scout's own credential.
	callers ReviewBackend
	// source is the extension's grants (grants.go); nil without one.
	source GrantSource
	cfg    Config
	logger *logpkg.Logger

	// sourceGate keeps the source's view of a cluster whole across Forget and
	// Stop: they hold it (write) from dropping the scopes until the source has
	// forgotten or stopped, so no scope attaches meanwhile to grants about to
	// be replaced, and no scope removed just before is still attached when the
	// source decides what still holds the cluster (attachSource and
	// removeIdle hold it to read). Order: sourceGate → regMu → mu, and
	// sourceGate → Scope.sourceMu → mu.
	sourceGate sync.RWMutex

	// regMu serializes the invalidation callbacks' registration (Acquire)
	// with their removal (Forget, Stop); see ensureCallback.
	regMu sync.Mutex

	mu     sync.Mutex
	scopes map[scopeKey]*Scope
	hints  map[string][]string
	// callbacks: clusters whose invalidation callback is registered.
	callbacks map[string]bool
	// generations moves when a cluster is forgotten: an Acquire that looked
	// before does not insert a scope for it afterwards.
	generations map[string]uint64
	stopped     bool
}

// NewRegistry creates the registry of Scout's own credential (the kubeconfig
// user).
func NewRegistry(backend Backend, cfg Config, logger *logpkg.Logger) *Registry {
	return &Registry{
		backend: backend, cfg: cfg.withDefaults(), logger: logger,
		scopes: make(map[scopeKey]*Scope), hints: make(map[string][]string),
		callbacks: make(map[string]bool), generations: make(map[string]uint64),
	}
}

// Config returns the effective configuration.
func (r *Registry) Config() Config {
	if r == nil {
		return DefaultConfig()
	}
	return r.cfg
}

// ForCallers reports a registry for the callers an extension acts as
// (NewGrantedRegistry), false for one of Scout's own credential (NewRegistry)
// and for nil. Its facets change together: scopes per groups set evaluated by
// the review client and the extension's grants (no hints, no namespace list),
// personal layers, informer identities from the grants; a registry of Scout's
// own credential instead filters what Scout itself reads (hints, limited
// enrichment, background readers over the namespaces it may read).
func (r *Registry) ForCallers() bool {
	return r != nil && r.callers != nil
}

func noRelease() {}

// identityOf is the caller's identity in ctx: the one identity of Scout's own
// credential, or the groups set an extension acts as (ok=false: no scope
// applies).
func (r *Registry) identityOf(ctx context.Context) (Identity, string, bool) {
	if r.callers == nil {
		return Identity{}, "", true
	}
	key, groups, user, ok := r.callers.CallerIdentity(ctx)
	if !ok {
		return Identity{}, "", false
	}
	return Identity{Key: key, Groups: append([]string(nil), groups...)}, user, true
}

// CallerScoped reports whether the caller in ctx reads clusters under
// its own identity: always in a registry of Scout's own credential (the
// kubeconfig user), in a registry for callers only when the extension acts as
// it (the caller credential takes it). False for a nil Registry.
// It tells "no scope applies — the caller reads as Scout" apart from "Acquire
// gave no scope for this caller" for readers that must fail closed on the
// latter (data read with Scout's identity, filtered per caller).
func (r *Registry) CallerScoped(ctx context.Context) bool {
	if r == nil {
		return false
	}
	_, _, ok := r.identityOf(ctx)
	return ok
}

// reviewProblem is the review backend's text for a configuration its review
// client cannot work around, "" for an ordinary failure (and always for a
// registry of Scout's own credential).
func (r *Registry) reviewProblem(err error) string {
	if err == nil || r.callers == nil {
		return ""
	}
	return r.callers.ReviewProblem(err)
}

// syntheticUser reports a user that names no person: empty, or one of the
// review backend's own identities (never a personal layer).
func (r *Registry) syntheticUser(user string) bool {
	return user == "" || (r.callers != nil && r.callers.Synthetic(user))
}

// isRemoteCluster: a remote cluster of a registry for callers (never
// of Scout's own credential).
func (r *Registry) isRemoteCluster(clusterID string) bool {
	return r.callers != nil && r.callers.IsRemoteCluster(clusterID)
}

// reviewClient is the client a scope evaluates with (identity.go).
func (r *Registry) reviewClient(ctx context.Context, clusterID string, identity Identity) (kubernetes.Interface, error) {
	if r.callers == nil {
		return r.backend.ClientFor(ctx, clusterID)
	}
	return r.callers.ReviewClient(ctx, clusterID, identity.Groups)
}

// Acquire returns the caller's scope of clusterID and the release of the
// reference taken (idempotent). nil and a no-op release when no scope
// applies: a nil or stopped Registry, a caller with no identity (identity.go),
// a cluster not — or no longer — in the kubeconfig: a late caller (a poll, a
// hook) must not bring back the scope of a cluster Forget dropped.
//
// The cluster's invalidation callback is registered before its first scope
// goes in, outside r.mu (Backend contract), so no invalidation can fall
// between a scope and its callback.
func (r *Registry) Acquire(ctx context.Context, clusterID string) (*Scope, func()) {
	if r == nil {
		return nil, noRelease
	}
	identity, _, ok := r.identityOf(ctx)
	if !ok {
		return nil, noRelease
	}
	key := scopeKey{cluster: clusterID, identity: identity.Key}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return nil, noRelease
	}
	if scope := r.scopes[key]; scope != nil {
		r.holdLocked(scope)
		r.mu.Unlock()
		return scope, r.releaser(scope)
	}
	generation := r.generations[clusterID]
	registered := r.callbacks[clusterID]
	r.mu.Unlock()

	if !r.backend.HasCluster(clusterID) {
		return nil, noRelease
	}
	// A remote cluster gets no invalidation callback: the cluster layer fires
	// them for kubeconfig clusters only, and nothing would ever unregister it
	// after the connection is gone. Its credential lifecycle calls Reset instead.
	if !registered && !r.isRemoteCluster(clusterID) && !r.ensureCallback(clusterID, generation) {
		return nil, noRelease
	}
	r.mu.Lock()
	if r.stopped || r.generations[clusterID] != generation {
		// Stopped or forgotten after the callback was registered: Forget/Stop
		// took it back themselves.
		r.mu.Unlock()
		return nil, noRelease
	}
	scope := r.scopes[key]
	if scope == nil {
		scope = newScope(r, key, identity)
		r.scopes[key] = scope
	}
	r.holdLocked(scope)
	r.mu.Unlock()
	return scope, r.releaser(scope)
}

// ensureCallback registers clusterID's invalidation callback unless it is.
// regMu serializes it with Forget and Stop, so a registration and an
// unregistration of one cluster never interleave: a cluster
// forgotten since generation was read gets none. regMu is never taken under
// r.mu or inside a callback, and r.mu is never held across a Backend call.
func (r *Registry) ensureCallback(clusterID string, generation uint64) bool {
	r.regMu.Lock()
	defer r.regMu.Unlock()
	r.mu.Lock()
	if r.stopped || r.generations[clusterID] != generation {
		r.mu.Unlock()
		return false
	}
	registered := r.callbacks[clusterID]
	r.mu.Unlock()
	if registered {
		return true
	}
	r.backend.RegisterInvalidation(clusterID, invalidationCallbackID, func() { r.resetCluster(clusterID) })
	r.mu.Lock()
	r.callbacks[clusterID] = true
	r.mu.Unlock()
	return true
}

// holdLocked takes a reference and cancels a pending removal. Requires r.mu.
func (r *Registry) holdLocked(scope *Scope) {
	scope.refs++
	if scope.removeTimer != nil {
		scope.removeTimer.Stop()
		scope.removeTimer = nil
	}
}

func (r *Registry) releaser(scope *Scope) func() {
	var once sync.Once
	return func() { once.Do(func() { r.release(scope) }) }
}

// release gives a reference back; the last one schedules the removal.
func (r *Registry) release(scope *Scope) {
	r.mu.Lock()
	defer r.mu.Unlock()
	scope.refs--
	if scope.refs > 0 || r.stopped || r.scopes[scope.key] != scope {
		return
	}
	scope.removeTimer = time.AfterFunc(r.cfg.RefreshTTL, func() { r.removeIdle(scope) })
}

// removeIdle removes a scope still without references. The count and the
// decision change under r.mu, so an Acquire racing the timer either holds the
// scope first (the removal is skipped) or comes after and creates a new one.
// The removal and the detach are one step for Forget (sourceGate).
func (r *Registry) removeIdle(scope *Scope) {
	r.sourceGate.RLock()
	defer r.sourceGate.RUnlock()
	r.mu.Lock()
	if r.scopes[scope.key] != scope || scope.refs > 0 {
		r.mu.Unlock()
		return
	}
	delete(r.scopes, scope.key)
	r.mu.Unlock()
	scope.stop()
	scope.detachSource()
}

// scopesOf returns clusterID's scopes.
func (r *Registry) scopesOf(clusterID string) []*Scope {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*Scope
	for key, scope := range r.scopes {
		if key.cluster == clusterID {
			out = append(out, scope)
		}
	}
	return out
}

// resetCluster is the invalidation callback: it runs under the cluster layer's
// lock, copies the cluster's scopes under a short r.mu and resets each outside
// it; it never registers or unregisters anything.
func (r *Registry) resetCluster(clusterID string) {
	for _, scope := range r.scopesOf(clusterID) {
		scope.reset()
	}
}

// Reset drops the evaluations of clusterID's scopes and tells their followers,
// keeping the scopes, their followers and their attachment to the grants:
// a remote cluster's credential ended or changed — a 401, or the extension
// reports it lost or replaced — while the cluster may still be served. Forget would stop the followers silently and leave open "All
// namespaces" streams on a dead scope; the remote credential lifecycle resets
// instead, and only forgets a key that stopped being a remote cluster's.
func (r *Registry) Reset(clusterID string) {
	if r == nil {
		return
	}
	r.resetCluster(clusterID)
}

// SetHints replaces clusterID's hints (validated by the caller: DNS-1123,
// deduplicated, sorted) and schedules a re-evaluation of the cluster's scope.
// The same set again changes nothing: every resubscription of the client's
// namespaces stream sends it, and a re-evaluation is a review per namespace.
// Only for Scout's own credential, by design: a registry for callers
// ignores hints.
func (r *Registry) SetHints(clusterID string, namespaces []string) {
	if r == nil || r.ForCallers() {
		return
	}
	r.mu.Lock()
	if sameNames(r.hints[clusterID], namespaces) {
		r.mu.Unlock()
		return
	}
	if len(namespaces) == 0 {
		delete(r.hints, clusterID)
	} else {
		r.hints[clusterID] = append([]string(nil), namespaces...)
	}
	r.mu.Unlock()
	for _, scope := range r.scopesOf(clusterID) {
		scope.dropEvaluation()
	}
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Hints returns clusterID's registered hints.
func (r *Registry) Hints(clusterID string) []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.hints[clusterID]...)
}

// Forget drops clusterID's scopes, hints and invalidation callback: the
// cluster left the kubeconfig, or the key stopped being a remote cluster's. The
// source forgets the cluster after its scopes detached, before any new scope
// attaches (sourceGate).
func (r *Registry) Forget(clusterID string) {
	if r == nil {
		return
	}
	r.sourceGate.Lock()
	defer r.sourceGate.Unlock()
	r.regMu.Lock()
	r.mu.Lock()
	r.generations[clusterID]++
	var scopes []*Scope
	for key, scope := range r.scopes {
		if key.cluster == clusterID {
			scopes = append(scopes, scope)
			r.dropLocked(key, scope)
		}
	}
	delete(r.hints, clusterID)
	registered := r.callbacks[clusterID]
	delete(r.callbacks, clusterID)
	r.mu.Unlock()
	if registered {
		r.backend.UnregisterInvalidation(clusterID, invalidationCallbackID)
	}
	r.regMu.Unlock()
	for _, scope := range scopes {
		scope.stop()
		scope.detachSource()
	}
	if r.source != nil {
		r.source.Forget(clusterID)
	}
}

// Stop stops every scope (Scout shutdown).
func (r *Registry) Stop() {
	if r == nil {
		return
	}
	r.sourceGate.Lock()
	defer r.sourceGate.Unlock()
	r.regMu.Lock()
	r.mu.Lock()
	r.stopped = true
	var scopes []*Scope
	for key, scope := range r.scopes {
		scopes = append(scopes, scope)
		r.dropLocked(key, scope)
	}
	callbacks := r.callbacks
	r.callbacks = make(map[string]bool)
	r.mu.Unlock()
	for clusterID := range callbacks {
		r.backend.UnregisterInvalidation(clusterID, invalidationCallbackID)
	}
	r.regMu.Unlock()
	for _, scope := range scopes {
		scope.stop()
		scope.detachSource()
	}
	if r.source != nil {
		r.source.Stop()
	}
}

// dropLocked removes a scope from the map and cancels its pending removal;
// the caller stops it and detaches it from the source (Forget, Stop).
// Requires r.mu.
func (r *Registry) dropLocked(key scopeKey, scope *Scope) {
	delete(r.scopes, key)
	if scope.removeTimer != nil {
		scope.removeTimer.Stop()
		scope.removeTimer = nil
	}
}

// dropEvaluation forgets the evaluation so the next use re-evaluates with the
// new hints — one in flight is overtaken, not installed — and tells the
// subscribers.
func (s *Scope) dropEvaluation() {
	s.mu.Lock()
	s.eval = nil
	s.advanceEpochLocked()
	s.generation++
	subscribers := s.subscriberList()
	s.mu.Unlock()
	notify(subscribers)
}

// grants.go — where a registry for callers learns which namespaces may grant
// something to a groups set or to a caller, and whom a caller's list informer
// reads as: an extension's GrantSource. The core evaluates what
// the source names — reviews, carry, retry, personal layers — and never reads
// grants itself; the source reports changes through GrantsChanged, which marks
// the scopes and layers they touch stale.
//
// Lifetime: a scope attaches to its cluster's source on its first evaluation
// (the set's or a layer's) and detaches when it is removed; Forget and Stop
// come after the scopes are gone.
package access

import (
	"context"
	"errors"

	"vortilis.com/vorpilot/internal/kubernetes/informer"
)

// ErrSourceUnavailable marks a source failure worth retrying (the grants
// cannot be read now): the evaluation fails, and IsTemporary reports it.
var ErrSourceUnavailable = errors.New("access grants are not available right now")

// ErrSubjectsUnavailable: the grants could not be read now for an informer
// identity (not in yet, the API server fails) — retry; never a reason to
// guess a key.
var ErrSubjectsUnavailable = errors.New("the cluster's RBAC bindings are not available right now")

// Candidates is where a groups set's grants may sit in a cluster.
type Candidates struct {
	// Names: the namespaces to review, sorted, at most the limit asked.
	Names []string
	// SharedOnly: the ones named only through every authenticated user.
	SharedOnly map[string]bool
	Truncated  bool
	// Problem: a configuration Scout cannot work around (the grants cannot
	// be read at all) — the scope reports it instead of namespaces.
	Problem string
}

// CallerGrants is what a cluster's grants name for one caller.
type CallerGrants struct {
	// Names: the caller's own namespaces, sorted, at most the limit asked.
	Names     []string
	Truncated bool
	// ClusterWide: a cluster-wide grant names the caller.
	ClusterWide bool
}

// GrantsChange is a debounced change of what a cluster's grants name.
type GrantsChange struct {
	// ClusterWide: the change is of cluster-wide grants (every namespace).
	ClusterWide bool
	// All: re-check everything (grants readable again after they were not).
	All bool
	// FirstFill: the first read is in — nothing named changed, but what was
	// decided without it may be stale.
	FirstFill bool
	// Groups (as the caller credential maps them), Users and Namespaces the
	// change touches.
	Groups, Users, Namespaces map[string]struct{}
}

// SubjectsGeneration identifies the state of a cluster's grants an informer
// identity was computed from — its namespace grants' and its cluster-wide
// grants' — a different value means it may be stale.
type SubjectsGeneration struct{ Namespaced, ClusterWide int64 }

// IdentityDecision is what InformerIdentity decided besides the identity.
type IdentityDecision struct {
	Generation SubjectsGeneration
	// Fallback is set when the grant source gives the caller with every group
	// it carries (informer.IdentityFull) instead of an identity chosen from the
	// grants: its reason, named by the source. The core counts it
	// (scout_informer_identity_fallbacks_total).
	Fallback string
}

// SubjectsChange is a change of who a cluster's grants name, for informer
// identities: ClusterWide for cluster-wide grants, otherwise those of
// Namespaces; All — re-check everything. Groups as the caller credential maps
// them, users as named.
type SubjectsChange struct {
	ClusterWide bool
	All         bool
	Namespaces  []string
	Groups      []string
	Users       []string
}

// GrantSourceFactory builds a registry for callers's source: cfg is the
// registry's configuration with defaults applied, changed its GrantsChanged.
type GrantSourceFactory func(cfg Config, changed func(clusterID string, change GrantsChange)) GrantSource

// GrantSource is an extension's grants of the clusters a registry for callers
// serves. Calls come without the registry's own locks, except Attach, which
// is called while the scope and the registry's Forget and Stop wait — it must
// not block nor call the registry. The source calls GrantsChanged without its
// own locks.
type GrantSource interface {
	// Attach keeps clusterID's grants read while a scope evaluates them;
	// detach once. Candidates and CallerGrants are asked only while attached.
	Attach(clusterID string) (detach func())
	// Candidates: where a binding may grant subjects (group names as the
	// caller credential maps them), waiting within ctx for the first read. An error wrapping
	// ErrSourceUnavailable is retried.
	Candidates(ctx context.Context, clusterID string, subjects []string, limit int) (Candidates, error)
	// CallerGrants: the caller's own grants; ok=false when they cannot be read
	// now (the set's evaluation reports why). A cluster-wide grant not read
	// yet does not count.
	CallerGrants(ctx context.Context, clusterID, user string, limit int) (grants CallerGrants, ok bool)
	// Forget: the cluster left (its scopes are gone); Stop: Scout shuts down.
	Forget(clusterID string)
	Stop()

	// HoldSubjects keeps clusterID's grants read for a subscription's informer
	// identities; the release is idempotent.
	HoldSubjects(clusterID string) (release func())
	// InformerIdentity is whom the caller in ctx reads a list of clusterID as,
	// of namespace or across the cluster ("") — the zero Identity when the
	// extension does not act as the caller; ErrSubjectsUnavailable when the grants
	// cannot be read now.
	InformerIdentity(ctx context.Context, clusterID, namespace string) (informer.Identity, IdentityDecision, error)
	SubjectsGenerationOf(clusterID string) SubjectsGeneration
	// OnSubjectsChanged registers a listener; it is called without registry
	// locks and must not block.
	OnSubjectsChanged(listener func(clusterID string, change SubjectsChange))
	// CallerFacingMessage rewrites an API server message about a user the
	// source's informer identities read as and the caller never heard of (a
	// shared identity's user) into words about the caller; any other message
	// comes back as it is.
	CallerFacingMessage(message string) string
}

// GrantsChanged (the source's report) marks stale the scopes and layers of
// clusterID the change touches. A first read of a cluster's namespace grants
// alone changes nothing — evaluations wait for it; that of its cluster-wide
// grants makes every subscriber read again.
func (r *Registry) GrantsChanged(clusterID string, change GrantsChange) {
	if r == nil {
		return
	}
	if change.ClusterWide {
		for _, scope := range r.scopesOf(clusterID) {
			switch {
			case change.All:
				scope.clusterBindingsChanged(nil, true)
			case change.FirstFill:
				scope.clusterBindingsFilled()
			default:
				scope.clusterBindingsChanged(change.Users, touches(scope.subjects, change.Groups))
			}
		}
		return
	}
	if change.FirstFill && !change.All {
		return
	}
	namespaces := make([]string, 0, len(change.Namespaces))
	for namespace := range change.Namespaces {
		namespaces = append(namespaces, namespace)
	}
	for _, scope := range r.scopesOf(clusterID) {
		touched := change.All || touches(scope.subjects, change.Groups)
		if touched {
			scope.markStale(namespaces, change.All)
		}
		scope.personalBindingsChanged(change.Users, change.Namespaces, touched, change.All, false)
	}
}

func touches(subjects []string, groups map[string]struct{}) bool {
	for _, subject := range subjects {
		if _, ok := groups[subject]; ok {
			return true
		}
	}
	return false
}

// attachSource makes scope keep its cluster's grants read, once, while it is
// in the registry; false in a registry of Scout's own credential, for a
// removed scope or after Stop.
// scope.sourceMu orders it with detachSource: a scope removed meanwhile
// detaches only after this returns; r.sourceGate keeps it out of a Forget or
// Stop in progress.
func (r *Registry) attachSource(scope *Scope) bool {
	if r.source == nil {
		return false
	}
	r.sourceGate.RLock()
	defer r.sourceGate.RUnlock()
	scope.sourceMu.Lock()
	defer scope.sourceMu.Unlock()
	if scope.sourceDetach != nil {
		return true
	}
	if scope.sourceGone {
		return false
	}
	r.mu.Lock()
	present := !r.stopped && r.scopes[scope.key] == scope
	r.mu.Unlock()
	if !present {
		return false
	}
	scope.sourceDetach = r.source.Attach(scope.clusterID)
	return true
}

// detachSource gives back scope's attachment, for good. Called outside r.mu,
// after the scope left the registry.
func (scope *Scope) detachSource() {
	scope.sourceMu.Lock()
	detach := scope.sourceDetach
	scope.sourceDetach, scope.sourceGone = nil, true
	scope.sourceMu.Unlock()
	if detach != nil {
		detach()
	}
}

// HoldSubjects keeps clusterID's grants read while the caller holds them (a
// subscription of a caller the extension acts as). A no-op without a source.
func (r *Registry) HoldSubjects(clusterID string) func() {
	if r == nil || r.source == nil {
		return noRelease
	}
	r.mu.Lock()
	stopped := r.stopped
	r.mu.Unlock()
	if stopped {
		return noRelease
	}
	return r.source.HoldSubjects(clusterID)
}

// CallerFacingMessage is the source's rewrite of an API server message for the
// caller (GrantSource.CallerFacingMessage); the message as it is without a
// registry or a source. Nil-safe.
func (r *Registry) CallerFacingMessage(message string) string {
	if r == nil || r.source == nil {
		return message
	}
	return r.source.CallerFacingMessage(message)
}

// InformerIdentity is the source's InformerIdentity; the zero Identity
// without a source (Scout's own credential).
func (r *Registry) InformerIdentity(ctx context.Context, clusterID, namespace string) (informer.Identity, IdentityDecision, error) {
	if r == nil || r.source == nil {
		return informer.Identity{}, IdentityDecision{}, nil
	}
	return r.source.InformerIdentity(ctx, clusterID, namespace)
}

// SubjectsGenerationOf is the source's SubjectsGenerationOf; zero without one.
func (r *Registry) SubjectsGenerationOf(clusterID string) SubjectsGeneration {
	if r == nil || r.source == nil {
		return SubjectsGeneration{}
	}
	return r.source.SubjectsGenerationOf(clusterID)
}

// OnSubjectsChanged registers listener with the source; nothing without one.
func (r *Registry) OnSubjectsChanged(listener func(clusterID string, change SubjectsChange)) {
	if r == nil || r.source == nil {
		return
	}
	r.source.OnSubjectsChanged(listener)
}

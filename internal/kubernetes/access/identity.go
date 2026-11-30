// identity.go — whose access a Scope describes.
//
// A registry of Scout's own credential (NewRegistry: the kubeconfig user) has
// one identity: one scope per cluster. A registry for
// callers (NewGrantedRegistry: an extension acts as its callers, and
// informers are shared per set of groups) gives each groups set a scope: it
// is evaluated by the extension's review client carrying the set's groups —
// group rights only, the same for everyone in the set, and independent of
// whoever happened to ask first. The caller's own user name is never part of
// the shared evaluation: decisions about one caller take it from that call,
// and a caller whose own bindings add to the set's gets a personal layer of
// the scope, keyed and evaluated by that name (scope_personal.go).
package access

import (
	"context"

	"k8s.io/client-go/kubernetes"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Identity names whose access a Scope describes.
type Identity struct {
	// Key is "" for Scout's own credential and, for a caller, the key the
	// review backend gives its groups set (ReviewBackend.CallerIdentity).
	Key string
	// Groups are the set's groups as the token carries them (unprefixed).
	Groups []string
}

// ReviewBackend is what a registry for callers needs on top of Backend: what
// only a process that acts as its callers can answer. An extension implements
// it by wrapping the cluster layer's adapter (kubernetes.AccessBackend).
type ReviewBackend interface {
	Backend
	// CallerIdentity is the key of the caller's groups set (which scope it
	// shares), its groups (unprefixed) and its user; ok=false when no scope
	// applies — Scout does not act as the caller (the caller credential
	// declines, no user, a background call), so it reads as itself.
	CallerIdentity(ctx context.Context) (key string, groups []string, user string, ok bool)
	// ReviewClient is the client a scope evaluates with: the extension's
	// review identity with groups, whatever identity ctx carries. An error
	// unless it acts as exactly that identity — a scope must never be
	// evaluated with Scout's own rights.
	ReviewClient(ctx context.Context, clusterID string, groups []string) (kubernetes.Interface, error)
	// ReviewProblem tells a configuration the extension's review client cannot
	// work around (it may not act as its review identity on this cluster) from
	// an ordinary failure: the text the caller is shown, "" for an ordinary
	// failure. The evaluation then succeeds with no namespaces and that
	// problem, and a groups set's cluster-wide right counts as a known no (the
	// caller's own right decides) — so only a refusal no retry can fix may
	// answer non-empty.
	ReviewProblem(err error) string
	// Synthetic reports a user that names no person (the extension's review
	// and informer identities): it never gets a personal layer.
	Synthetic(user string) bool
	// CallerClient is the client a personal layer evaluates with:
	// user with groups, as that caller's own requests read. An error unless it
	// impersonates exactly user — never Scout's own rights.
	CallerClient(ctx context.Context, clusterID, user string, groups []string) (kubernetes.Interface, error)
	// SubjectGroups maps groups to the names the API server sees for them
	// (the extension's mapping) — the names a RoleBinding must carry to bind
	// them.
	SubjectGroups(groups []string) []string
	// IsRemoteCluster reports a cluster an extension serves remotely: its
	// grants are read by that connection's own access identity, so the fix for
	// grants that cannot be read is on the remote side, not a ServiceAccount's
	// RBAC.
	IsRemoteCluster(clusterID string) bool
}

// NewGrantedRegistry creates the registry for callers: one scope per (cluster,
// groups set), no hints, candidates and informer identities from the
// extension's grants (grants.go). newSource builds the source with the
// registry's configuration (defaults applied) and its GrantsChanged to report
// to; nil leaves the registry without one — no caller's scope can be
// evaluated (tests of the wiring).
func NewGrantedRegistry(backend ReviewBackend, newSource GrantSourceFactory, cfg Config, logger *logpkg.Logger) *Registry {
	registry := NewRegistry(backend, cfg, logger)
	registry.callers = backend
	if newSource != nil {
		registry.source = newSource(registry.cfg, registry.GrantsChanged)
	}
	return registry
}

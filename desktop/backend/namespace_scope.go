/**
 * namespace_scope.go - Desktop backend wrapper for Scout AuthService namespace scope
 *
 * A kubeconfig user with rights in only some namespaces cannot list them.
 * The frontend registers the namespaces it works in (hints) and reads back
 * which of them, plus the kubeconfig context's, the user may work with:
 * - SetNamespaceScope: replace the hints for a cluster, get the scope
 * - GetNamespaceScope: the scope (refresh = re-evaluate now)
 *
 * This wrapper serves Desktop (Wails); Server clients reach the same RPCs over
 * gRPC-Web, where Scout finds the namespaces itself (no hints).
 */
package backend

import (
	"context"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// NamespaceAccess - one evaluated namespace (matches types-sessions.ts)
type NamespaceAccess struct {
	Name        string `json:"name"`
	State       string `json:"state"` // ACCESSIBLE | NO_ACCESS | NOT_FOUND | UNKNOWN
	FromContext bool   `json:"fromContext"`
	Hinted      bool   `json:"hinted"`
}

// NamespaceScope - the user's namespace scope in a cluster
type NamespaceScope struct {
	Limited          bool              `json:"limited"` // may not list namespaces cluster-wide
	ContextNamespace string            `json:"contextNamespace"`
	Namespaces       []NamespaceAccess `json:"namespaces"`
	Truncated        bool              `json:"truncated"`
	// UnlistedNoAccess: a namespace missing from Namespaces gives the user
	// nothing to read (always false on Desktop).
	UnlistedNoAccess bool `json:"unlistedNoAccess"`
	// Problem: why the scope could not be built; Namespaces is then empty.
	Problem string `json:"problem"`
}

// SetNamespaceScope replaces the cluster's namespace hints and returns the re-evaluated scope.
func (b *ScoutBackend) SetNamespaceScope(clusterId string, namespaces []string) (NamespaceScope, error) {
	resp, err := b.authClient.SetNamespaceScope(
		context.Background(),
		&scoutv1.SetNamespaceScopeRequest{ClusterId: clusterId, Namespaces: namespaces},
	)
	if err != nil {
		return NamespaceScope{}, err
	}
	return convertNamespaceScope(resp), nil
}

// GetNamespaceScope returns the cluster's namespace scope; refresh re-evaluates at once.
func (b *ScoutBackend) GetNamespaceScope(clusterId string, refresh bool) (NamespaceScope, error) {
	resp, err := b.authClient.GetNamespaceScope(
		context.Background(),
		&scoutv1.GetNamespaceScopeRequest{ClusterId: clusterId, Refresh: refresh},
	)
	if err != nil {
		return NamespaceScope{}, err
	}
	return convertNamespaceScope(resp), nil
}

func convertNamespaceScope(scope *scoutv1.NamespaceScope) NamespaceScope {
	result := NamespaceScope{
		Limited:          scope.GetLimited(),
		ContextNamespace: scope.GetContextNamespace(),
		Truncated:        scope.GetTruncated(),
		UnlistedNoAccess: scope.GetUnlistedNoAccess(),
		Problem:          scope.GetProblem(),
		Namespaces:       make([]NamespaceAccess, 0, len(scope.GetNamespaces())),
	}
	for _, ns := range scope.GetNamespaces() {
		result.Namespaces = append(result.Namespaces, NamespaceAccess{
			Name:        ns.GetName(),
			State:       namespaceAccessState(ns.GetState()),
			FromContext: ns.GetFromContext(),
			Hinted:      ns.GetHinted(),
		})
	}
	return result
}

func namespaceAccessState(state scoutv1.NamespaceAccessState) string {
	switch state {
	case scoutv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_ACCESSIBLE:
		return "ACCESSIBLE"
	case scoutv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NO_ACCESS:
		return "NO_ACCESS"
	case scoutv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NOT_FOUND:
		return "NOT_FOUND"
	default:
		return "UNKNOWN"
	}
}

// subscriptionScopeName maps the scope of an all-namespaces subscription
// to the frontend's 'CLUSTER' | 'NAMESPACES'; "" when unset.
func subscriptionScopeName(scope scoutv1.SubscriptionScope) string {
	switch scope {
	case scoutv1.SubscriptionScope_SUBSCRIPTION_SCOPE_CLUSTER:
		return "CLUSTER"
	case scoutv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES:
		return "NAMESPACES"
	default:
		return ""
	}
}

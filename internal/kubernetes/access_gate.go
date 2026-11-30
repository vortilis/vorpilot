// access_gate.go is the cluster visibility gate of ClusterManager:
// a caller may not reach a cluster an extension's visibility policy hides
// from them, and the refusal looks exactly like a kubeconfig context that does
// not exist.
//
// The gate is consulted at the points every user-driven path to a cluster
// converges on: execRestConfig (every per-user rest.Config), InformerPool.
// GetOrCreate (before its cache hit), ParseGVRContext / IsNamespacedContext
// (which answer from shared discovery caches), plus the entry checks in the
// service layer (WatchResources, exec input/output, requireClusterReady).
//
// Identity extraction is deliberately NOT here: the AccessGate implementation
// (an extension's) decides from ctx, so this package stays free of policy. The
// one thing CheckAccess reads itself is whether ctx carries an informer's
// identity, which it does not hand to the gate. Without an extension's gate
// every cluster is reachable — behaviour unchanged.
package kubernetes

import (
	"context"
	"errors"
	"fmt"

	"vortilis.com/vorpilot/internal/clusteraccess"
	"vortilis.com/vorpilot/internal/identity"
)

// AccessGate decides whether the caller identified by ctx may reach a
// cluster. Contract for implementations:
//   - ctx without a verified identity (system / background paths, a request
//     authenticated otherwise) → clusteraccess.OutcomeVisible;
//   - otherwise the decision of the current policy snapshot (whom it exempts
//     is its own policy), with
//     clusteraccess.OutcomeNotLoaded while the policy has not been read yet;
//   - cheap and non-blocking: it runs on every rest.Config build and every
//     informer acquire.
//
// An informer identity (identity.IsInformerIdentity) never reaches it: CheckAccess
// passes it, so an implementation need not handle the users informers read as.
type AccessGate interface {
	Check(ctx context.Context, key clusteraccess.Key) clusteraccess.Outcome
}

// AccessGateFunc adapts a plain function to AccessGate.
type AccessGateFunc func(ctx context.Context, key clusteraccess.Key) clusteraccess.Outcome

// Check implements AccessGate.
func (f AccessGateFunc) Check(ctx context.Context, key clusteraccess.Key) clusteraccess.Outcome {
	return f(ctx, key)
}

// accessGateBox lets the interface value live behind an atomic.Pointer: the
// gate is read on hot paths, so a lock-free load beats an RWMutex, and a box
// published once is never mutated.
type accessGateBox struct {
	gate AccessGate
}

// SetAccessGate installs the visibility gate (nil removes it). Meant to be
// called once during wiring, before the ClusterManager serves requests; a
// later call is still race-free and takes effect for subsequent checks.
func (cm *ClusterManager) SetAccessGate(gate AccessGate) {
	if gate == nil {
		cm.accessGate.Store(nil)
		return
	}
	cm.accessGate.Store(&accessGateBox{gate: gate})
}

// CheckAccess applies the visibility gate to clusterID for the caller in ctx.
//
// Returns:
//   - nil when no gate is installed, the cluster is visible, or clusterID is
//     not a member at all (no kubeconfig context and no key the remote
//     provider owns) — the normal not-found path then answers as before;
//   - nil for an informer identity (identity.IsInformerIdentity): its
//     groups are those the cluster's bindings name, not the caller's token, and
//     the pool has gated the caller before building with it;
//   - for an invisible cluster, an error with exactly the text of a missing
//     kubeconfig context that satisfies errors.Is(err, ErrClusterContextNotFound)
//     (so every RPC maps it as it maps an absent context) and
//     errors.Is(err, clusteraccess.ErrNotVisible);
//   - while the policy is not loaded, an error satisfying
//     errors.Is(err, clusteraccess.ErrVisibilityNotLoaded) (k8sstatus → Unavailable).
//
// The key comes from AccessKey (the routing rule: an existing kubeconfig
// context is direct even when the remote provider also owns its name;
// otherwise a key the provider owns is remote).
// Nil-receiver safe.
func (cm *ClusterManager) CheckAccess(ctx context.Context, clusterID string) error {
	if cm == nil {
		return nil
	}
	if cm.accessGate.Load() == nil || identity.IsInformerIdentity(ctx) {
		return nil
	}
	key, member := cm.AccessKey(clusterID)
	return cm.checkAccessKey(ctx, clusterID, key, member)
}

// checkAccessKey is CheckAccess for a key AccessKey has already classified. A
// path that serves a config classifies once and routes by the very key the gate
// decided (execRestConfig, RestConfigOwnCredential), so neither a kubeconfig
// change nor a provider installed between two reads can serve a cluster under
// a decision made for another key — or under none. Nil-receiver safe.
func (cm *ClusterManager) checkAccessKey(ctx context.Context, clusterID string, key clusteraccess.Key, member bool) error {
	if cm == nil || !member {
		return nil
	}
	box := cm.accessGate.Load()
	if box == nil || identity.IsInformerIdentity(ctx) {
		return nil
	}
	switch box.gate.Check(ctx, key) {
	case clusteraccess.OutcomeVisible:
		return nil
	case clusteraccess.OutcomeNotLoaded:
		return fmt.Errorf("cluster %q: %w", clusterID, clusteraccess.ErrVisibilityNotLoaded)
	default:
		return NewAccessRefusedError(clusterID)
	}
}

// AccessKey is THE classification of clusterID into a visibility key: the
// one CheckAccess hands to the gate and the one an extension's visibility
// closure decides sessions and streams by — both must see
// the same key, so there is no second copy of this rule. member=false means
// the ID names nothing this replica could serve (no kubeconfig context and no
// key of the remote provider's shape). An existing kubeconfig context is
// direct (it wins over a remote key of the same name), otherwise a key the
// provider owns is remote. The paths that serve a config classify once and
// route by this key (checkAccessKey): a non-member is not found, a remote key
// goes only to the provider and a direct one only to kubeconfig, so a cluster is
// served only under the key the gate decided — neither a missing provider, nor
// one installed or swapped mid-call, nor one that would answer any key can let
// a hidden cluster through. Reads the context map under its read lock; nil
// receiver → not a member.
func (cm *ClusterManager) AccessKey(clusterID string) (clusteraccess.Key, bool) {
	if cm == nil {
		return clusteraccess.Key{}, false
	}
	if cm.clusterExists(clusterID) {
		return clusteraccess.Key{ID: clusterID}, true
	}
	if cm.IsRemoteClusterKey(clusterID) {
		return clusteraccess.Key{ID: clusterID, Remote: true}, true
	}
	return clusteraccess.Key{}, false
}

// accessRefusedError is the refusal for an invisible cluster. Its text is
// built with the same format as rawRestConfigForContext's missing-context
// error (cluster_client.go) — pinned by TestAccessRefusedError_SameTextAsMissingContext —
// and it unwraps to both ErrClusterContextNotFound (status mapping) and
// clusteraccess.ErrNotVisible (so callers that must not cache a refusal can tell
// it from a genuinely absent context).
type accessRefusedError struct {
	clusterID string
}

func (e *accessRefusedError) Error() string {
	return fmt.Sprintf("context %q not found: %s", e.clusterID, ErrClusterContextNotFound.Error())
}

func (e *accessRefusedError) Unwrap() []error {
	return []error{ErrClusterContextNotFound, clusteraccess.ErrNotVisible}
}

// NewAccessRefusedError returns the refusal CheckAccess gives for an invisible
// cluster. Exported for the paths that close or refuse outside the
// ClusterManager (stream closure on a policy change) and must answer with the
// same text as a missing kubeconfig context.
func NewAccessRefusedError(clusterID string) error {
	return &accessRefusedError{clusterID: clusterID}
}

// IsAccessRefusal reports whether err is a visibility refusal from CheckAccess
// — invisible or policy not loaded — anywhere in its chain. A genuinely
// missing kubeconfig context is NOT a refusal.
func IsAccessRefusal(err error) bool {
	return errors.Is(err, clusteraccess.ErrNotVisible) || errors.Is(err, clusteraccess.ErrVisibilityNotLoaded)
}

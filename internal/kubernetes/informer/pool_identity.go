// pool_identity.go — the pool side of caller-chosen informer identities
// (identity.go): acquiring an entry keyed and built by an identity, refusing
// a client that would not read as it, and giving back a reference its holder
// left for another informer.
//
// An entry keyed by an identity serves everyone who resolves to that key, so
// its client must read as that identity and nothing else. The core cannot
// tell how an extension acts as its callers, but it can see the result: the
// request info of the built client. A client that does not impersonate the
// entry's user — the extension's caller credential stopped acting between
// choosing the identity and building the client — would read as Scout's own
// credential under a key
// meant for a caller, so the build is refused (ErrIdentityNotActed) on create,
// revive, refresh and credential swap alike. The other direction — Scout's own
// identity chosen for a caller the extension acts as — is refused at
// acquisition.
package informer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"vortilis.com/vorpilot/internal/kubernetes"
)

// ErrIdentityNotActed: the cluster credential does not act as the identity
// the informer is keyed by. The error is also a ServiceUnavailable status
// (identityNotActed): a subscription fails retryably, choosing its identity
// again when it reconnects, and the gRPC code is Unavailable. A refused
// refresh or credential swap leaves the entry stopped with its fixed identity:
// a later revive succeeds once the credential acts again.
var ErrIdentityNotActed = errors.New("the cluster credential does not act as the informer's identity")

// identityNotActedError is a ServiceUnavailable status that is also
// ErrIdentityNotActed.
type identityNotActedError struct{ *apierrors.StatusError }

func (identityNotActedError) Is(target error) bool { return target == ErrIdentityNotActed }

// identityNotActed is the refusal of a build or acquisition for clusterName.
func identityNotActed(clusterName string) error {
	return identityNotActedError{apierrors.NewServiceUnavailable(fmt.Sprintf(
		"cluster %s cannot be read as you right now; retry later", clusterName))}
}

// identityActed reports whether a client with info may serve an entry keyed by
// identityKey and reading as identityUser: an entry of Scout's own credential
// (no key) always; an entry keyed by an identity only when the client
// impersonates exactly its user.
func identityActed(identityKey, identityUser string, info kubernetes.AuthRequestInfo) bool {
	if identityKey == "" {
		return true
	}
	return identityUser != "" && info.IsImpersonated() && info.ImpersonatedUser() == identityUser
}

// checkIdentityActed refuses the clients of a build of mi that do not read as
// its identity. A test client (SetDynamicClientForTesting) has no rest config
// and no request info to judge, and is let through.
func checkIdentityActed(clients informerClients, mi *ManagedInformer, clusterName string, info kubernetes.AuthRequestInfo) error {
	if clients.restConfig == nil || identityActed(mi.identityKey, mi.identityUser, info) {
		return nil
	}
	return identityNotActed(clusterName)
}

// GetOrCreateAs is GetOrCreate for a caller-facing informer whose identity the
// caller has chosen: the entry is keyed by id.Key() and a new one
// reads as id on its first build and on every revive and credential refresh.
// ctx is the caller's own: the visibility gate (CheckAccess) answers for the
// caller, never for id — a shared identity carries only the groups bindings
// name, and a cluster may be visible through another group of the caller.
// Scout's own identity for a caller the extension acts as is refused
// (ErrIdentityNotActed): it would serve the caller Scout's view.
func (p *InformerPool) GetOrCreateAs(ctx context.Context, clusterName, resourceType, namespace string, id Identity) (*ManagedInformer, error) {
	p.metrics.GetOrCreateCalls.Inc()
	if strings.Contains(resourceType, projectionSeparator) {
		return nil, fmt.Errorf("invalid resource type %q", resourceType)
	}
	if err := p.checkChosenIdentity(ctx, clusterName, id); err != nil {
		return nil, err
	}
	key := p.generateKey(clusterName, resourceType, namespace, id.Key())
	return p.getOrCreate(ctx, clusterName, resourceType, namespace, id.Key(), key, entryOptions{identity: &id})
}

// checkChosenIdentity refuses Scout's own identity chosen for a caller in ctx
// the extension acts as. The identity was chosen before the caller credential
// began acting — the next attempt chooses again — or by a caller bug.
func (p *InformerPool) checkChosenIdentity(ctx context.Context, clusterName string, id Identity) error {
	if id.Kind == IdentityScout && p.CallerKeyFor(ctx) != "" {
		return identityNotActed(clusterName)
	}
	return nil
}

// entryIdentity is the identity a new entry keeps: the one the caller chose
// (GetOrCreateAs), or none (Scout's own credential).
func entryIdentity(chosen *Identity) (string, []string) {
	if chosen == nil || chosen.Kind == IdentityScout {
		return "", nil
	}
	return chosen.User, append([]string(nil), chosen.Groups...)
}

// ReleaseInformerNow is ReleaseInformer for a reference the caller gave up
// because it moved to another informer: the last one stops the
// entry at once instead of keeping it warm for the TTL — a binding change
// would otherwise keep two informers of every affected list for that long.
// A suspended cluster keeps its cache as with any release.
func (p *InformerPool) ReleaseInformerNow(mi *ManagedInformer) error {
	if mi == nil {
		return nil
	}
	p.metrics.ReleaseCalls.Inc()
	key := mi.GetKey()
	value, exists := p.informers.Load(key)
	if !exists || value.(*ManagedInformer) != mi {
		return fmt.Errorf("informer %s is no longer in the pool", key)
	}
	return p.releaseEntry(mi, key, true)
}

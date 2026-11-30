// identity.go — the identity a caller-facing informer reads as, and its key.
// An extension that acts as its callers chooses it (its grant source), so that
// users whose groups differ only in groups no binding names share one
// informer:
//
//   - shared: a user that names no person with the caller's groups that
//     bindings name — shared by everyone with that set of groups;
//   - personal: the caller with those groups, when a binding names the caller
//     itself — its own bindings must apply, so not shared;
//   - full: the caller with every group it carries — for clusters whose
//     permissions do not come from bindings alone, and when the bindings
//     cannot be read; not shared either.
//
// The zero Identity is Scout's own credential (no extension acting as callers,
// background readers): key "", nothing acted as. Groups are as in the verified context;
// the extension's caller credential maps them.
package informer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"sort"

	"vortilis.com/vorpilot/internal/identity"
)

// IdentityKind tells how an informer's identity was chosen; it is part of the
// key, so informers of different kinds are never shared.
type IdentityKind string

const (
	// IdentityScout is Scout's own credential (the zero Identity).
	IdentityScout IdentityKind = ""
	// IdentityShared is a user that names no person with the caller's groups
	// that bindings name: shared by everyone with that set of groups.
	IdentityShared IdentityKind = "c"
	// IdentityPersonal is the caller with the groups that bindings name.
	IdentityPersonal IdentityKind = "p"
	// IdentityFull is the caller with every group it carries.
	IdentityFull IdentityKind = "t"
)

// Identity is what an informer acts as. Groups must not be mutated after it
// is handed to the pool.
type Identity struct {
	Kind   IdentityKind
	User   string
	Groups []string
}

// FollowsGrants reports an identity chosen from the bindings (shared or
// personal): a change of the bindings may widen it, and an open subscription
// then moves to the wider one (WidenedBy).
func (id Identity) FollowsGrants() bool {
	return id.Kind == IdentityShared || id.Kind == IdentityPersonal
}

// Key is the informer-key suffix of id: "" for Scout's own credential,
// otherwise "<kind>:<hex sha-256>" of the user and the sorted groups, each
// length-prefixed so that no two different identities encode alike ([""] and
// [] differ, as do user "a" with group "b" and user "ab"). Unrelated to the
// caller credential's key or any groups hash an extension reports.
func (id Identity) Key() string {
	if id.Kind == IdentityScout {
		return ""
	}
	groups := append([]string(nil), id.Groups...)
	sort.Strings(groups)
	h := sha256.New()
	writeField(h, string(id.Kind))
	writeField(h, id.User)
	var count [8]byte
	binary.BigEndian.PutUint64(count[:], uint64(len(groups)))
	h.Write(count[:])
	for _, group := range groups {
		writeField(h, group)
	}
	return string(id.Kind) + ":" + hex.EncodeToString(h.Sum(nil))
}

// writeField writes s length-prefixed.
func writeField(h interface{ Write([]byte) (int, error) }, s string) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(s)))
	_, _ = h.Write(length[:])
	_, _ = h.Write([]byte(s))
}

// WidenedBy reports whether next reads more than id: a group id lacks, or
// the caller's own name where id read as a shared identity's user. Only then
// does an open subscription move to next; a narrower next reads no
// more than id does. Full and Scout identities never move.
func (id Identity) WidenedBy(next Identity) bool {
	if id.Kind == IdentityFull || id.Kind == IdentityScout ||
		next.Kind == IdentityFull || next.Kind == IdentityScout {
		return false
	}
	if next.Kind == IdentityPersonal && id.Kind == IdentityShared {
		return true
	}
	have := make(map[string]bool, len(id.Groups))
	for _, group := range id.Groups {
		have[group] = true
	}
	for _, group := range next.Groups {
		if !have[group] {
			return true
		}
	}
	return false
}

// Context returns ctx carrying id instead of whatever identity it carried:
// none for Scout's own credential, otherwise an informer identity the
// visibility gate does not judge — callers gate the caller's own ctx first.
func (id Identity) Context(ctx context.Context) context.Context {
	ctx = identity.ContextWithoutIdentity(ctx)
	if id.Kind == IdentityScout {
		return ctx
	}
	return identity.ContextWithInformerIdentity(ctx, id.User, append([]string(nil), id.Groups...))
}

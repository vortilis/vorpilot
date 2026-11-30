// context_export.go exports the ways other packages change the identity in a
// context outside the guard: ContextWithIdentity injects one (tests, a
// caller's identity kept for later requests), ContextWithInformerIdentity
// injects an informer's and ContextWithoutIdentity removes it (an informer
// that must read as Scout's own credential). The withUser/withGroups helpers
// stay private.
package identity

import (
	"context"
	"time"
)

// ContextWithIdentity returns a context with user and groups set.
// Intended for tests and internal callers that need to inject identity
// without going through the guard. A nil groups slice keeps
// whatever groups ctx already carries; start from ContextWithoutIdentity to
// get exactly user and groups. The result is never an informer identity.
func ContextWithIdentity(ctx context.Context, user string, groups []string) context.Context {
	ctx = withUser(ctx, user)
	if groups != nil {
		ctx = withGroups(ctx, groups)
	}
	return ctx
}

// ContextWithVerifiedIdentity is ContextWithIdentity as the guard sets it,
// with the verified ID token's iat (IssuedAtFromContext). Intended for tests
// of code that checks token freshness.
func ContextWithVerifiedIdentity(ctx context.Context, user string, groups []string, issuedAt time.Time) context.Context {
	ctx = withVerifiedUser(ctx, user, issuedAt)
	if groups != nil {
		ctx = withGroups(ctx, groups)
	}
	return ctx
}

// ContextWithInformerIdentity is ContextWithIdentity for the identity an
// informer reads as — for instance the groups that the cluster's bindings
// name, with a user that names no person — never the caller's whole token
// unless chosen so. A caller credential acts as it like any identity; the
// visibility gate does not decide by it
// (IsInformerIdentity) — the caller who acquires the informer has passed the
// gate with its own token, and a group that only makes a cluster visible is
// not in an informer's identity. It switches the visibility gate off for ctx:
// only the informer package may call it, and TestInformerIdentity_CallSites
// pins the call sites.
func ContextWithInformerIdentity(ctx context.Context, user string, groups []string) context.Context {
	ctx = context.WithValue(ctx, userKey, identityValues{user: user, informer: true})
	if groups != nil {
		ctx = withGroups(ctx, groups)
	}
	return ctx
}

// IsInformerIdentity reports whether ctx carries an informer's identity
// (ContextWithInformerIdentity).
func IsInformerIdentity(ctx context.Context) bool {
	return identityOf(ctx).informer
}

// ContextWithoutIdentity returns ctx with no user, groups or access token
// — what a background caller carries — keeping its deadline and cancellation.
// A caller credential and the visibility gate treat it as Scout itself.
func ContextWithoutIdentity(ctx context.Context) context.Context {
	return withAccessToken(withGroups(withUser(ctx, ""), nil), "")
}

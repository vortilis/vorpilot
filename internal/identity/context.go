// Package identity carries "who calls" through a request context — the user,
// the groups, whether the identity is an informer's, the issued-at time of the
// verified token and the access token — without knowing how the caller was
// authenticated. The core reads it; an extension's guard writes it with
// ContextWithVerifiedToken. Without such a guard the identity is empty.
//
// context.go: the context values, their readers and the guard's setter. What
// a user or a group means — an administrator, a visibility group — is the
// extension's decision, not the core's.
package identity

import (
	"context"
	"time"
)

// contextKey is a private type for identity context keys to avoid collisions.
type contextKey int

const (
	userKey contextKey = iota
	groupsKey
	accessTokenKey // the caller's access token, for whoever must check it
)

// identityValues is the user, whether the identity is an informer's
// (context_export.go) and the iat of the ID token the guard verified, in one
// context node: an identity change replaces all three, so no path can keep the
// mark — or another token's freshness — under another user.
type identityValues struct {
	user     string
	informer bool
	issuedAt time.Time
}

// withUser stores the user identity in context, as no informer's: every
// identity change — the guard, ContextWithIdentity, ContextWithoutIdentity —
// clears the mark ContextWithInformerIdentity sets and the token's iat.
func withUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, userKey, identityValues{user: user})
}

// withVerifiedUser is withUser for a verified token, which also records the ID
// token's iat (an extension may act only on a fresh token).
func withVerifiedUser(ctx context.Context, user string, issuedAt time.Time) context.Context {
	return context.WithValue(ctx, userKey, identityValues{user: user, issuedAt: issuedAt})
}

// withGroups stores the groups in context.
func withGroups(ctx context.Context, groups []string) context.Context {
	return context.WithValue(ctx, groupsKey, groups)
}

// withAccessToken stores the access token in context.
func withAccessToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, accessTokenKey, token)
}

// ContextWithVerifiedToken is the guard's setter: the identity of a verified ID
// token — user, groups (always replaced, nil included), the token's iat — and
// the access token when the request carried one (an empty accessToken leaves
// ctx's as it is). Only an extension's guard calls it; TestInformerIdentity_CallSites
// pins that.
func ContextWithVerifiedToken(ctx context.Context, user string, groups []string, issuedAt time.Time, accessToken string) context.Context {
	ctx = withGroups(withVerifiedUser(ctx, user, issuedAt), groups)
	if accessToken != "" {
		ctx = withAccessToken(ctx, accessToken)
	}
	return ctx
}

// IssuedAtFromContext returns the iat of the ID token the guard verified for
// ctx's identity, or the zero time when the identity did not come from the
// guard or the token had no iat.
func IssuedAtFromContext(ctx context.Context) time.Time {
	return identityOf(ctx).issuedAt
}

// identityOf is the identityValues of ctx (zero when none was set).
func identityOf(ctx context.Context) identityValues {
	v, _ := ctx.Value(userKey).(identityValues)
	return v
}

// UserFromContext returns the user identity from context, or "" if not set.
func UserFromContext(ctx context.Context) string {
	return identityOf(ctx).user
}

// GroupsFromContext returns the groups from context, or nil if not set.
// The returned slice MUST NOT be mutated by callers (no append, no sort, no in-place modification).
// If a mutable copy is needed, callers must copy explicitly.
func GroupsFromContext(ctx context.Context) []string {
	v, _ := ctx.Value(groupsKey).([]string)
	return v
}

// AccessTokenFromContext returns the access token from context, or "" if not set.
func AccessTokenFromContext(ctx context.Context) string {
	v, _ := ctx.Value(accessTokenKey).(string)
	return v
}

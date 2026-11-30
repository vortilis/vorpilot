// context_test.go tests the identity context helpers: user/groups extraction
// and the guard's setter.
package identity

import (
	"context"
	"testing"
	"time"
)

func TestUserFromContext_Empty(t *testing.T) {
	ctx := context.Background()
	if got := UserFromContext(ctx); got != "" {
		t.Errorf("expected empty string, got %q", got)
	}
}

func TestUserFromContext_Set(t *testing.T) {
	ctx := withUser(context.Background(), "alice@example.com")
	if got := UserFromContext(ctx); got != "alice@example.com" {
		t.Errorf("expected alice@example.com, got %q", got)
	}
}

// TestIssuedAtFromContext_OnlyTheGuardsOwnIdentity pins that the verified
// token's iat lives with the user it was verified for: any other
// identity change in a derived context forgets it.
func TestIssuedAtFromContext_OnlyTheGuardsOwnIdentity(t *testing.T) {
	issuedAt := time.Unix(2_000_000_000, 0)
	verified := withVerifiedUser(context.Background(), "alice@example.com", issuedAt)
	if got := IssuedAtFromContext(verified); !got.Equal(issuedAt) {
		t.Fatalf("issued at = %v, want %v", got, issuedAt)
	}
	for name, ctx := range map[string]context.Context{
		"background":  context.Background(),
		"other user":  ContextWithIdentity(verified, "bob@example.com", []string{"dev"}),
		"no identity": ContextWithoutIdentity(verified),
		"informer":    ContextWithInformerIdentity(verified, "alice@example.com", nil),
	} {
		if got := IssuedAtFromContext(ctx); !got.IsZero() {
			t.Errorf("%s: issued at = %v, want zero", name, got)
		}
	}
}

func TestGroupsFromContext_Empty(t *testing.T) {
	ctx := context.Background()
	if got := GroupsFromContext(ctx); got != nil {
		t.Errorf("expected nil, got %v", got)
	}
}

func TestGroupsFromContext_Set(t *testing.T) {
	groups := []string{"admins", "developers"}
	ctx := withGroups(context.Background(), groups)
	got := GroupsFromContext(ctx)
	if len(got) != 2 || got[0] != "admins" || got[1] != "developers" {
		t.Errorf("expected [admins developers], got %v", got)
	}
}

// TestInformerIdentity_OnlyItsOwnContext: the informer mark comes only from
// ContextWithInformerIdentity, and any later identity change clears it.
func TestInformerIdentity_OnlyItsOwnContext(t *testing.T) {
	informer := ContextWithInformerIdentity(context.Background(), "test:shared", []string{"dev"})
	if !IsInformerIdentity(informer) || UserFromContext(informer) != "test:shared" {
		t.Fatal("an informer identity must be marked and carry its user")
	}
	for name, ctx := range map[string]context.Context{
		"background":  context.Background(),
		"guard":       ContextWithVerifiedToken(informer, "alice@example.com", []string{"dev"}, time.Time{}, ""),
		"re-identity": ContextWithIdentity(informer, "alice@example.com", []string{"dev"}),
		"no identity": ContextWithoutIdentity(informer),
	} {
		if IsInformerIdentity(ctx) {
			t.Errorf("%s: marked as an informer identity", name)
		}
	}
}

// TestContextWithVerifiedToken_AsTheGuardSetsIt: user, iat and groups are
// always replaced (nil groups included), the access token only when present.
func TestContextWithVerifiedToken_AsTheGuardSetsIt(t *testing.T) {
	issuedAt := time.Unix(2_000_000_000, 0)
	base := withAccessToken(withGroups(withUser(context.Background(), "old"), []string{"old"}), "old-token")

	ctx := ContextWithVerifiedToken(base, "alice@example.com", []string{"dev"}, issuedAt, "new-token")
	if UserFromContext(ctx) != "alice@example.com" || !IssuedAtFromContext(ctx).Equal(issuedAt) ||
		len(GroupsFromContext(ctx)) != 1 || AccessTokenFromContext(ctx) != "new-token" {
		t.Fatalf("verified identity not set: user %q groups %v token %q", UserFromContext(ctx), GroupsFromContext(ctx), AccessTokenFromContext(ctx))
	}

	noGroups := ContextWithVerifiedToken(base, "alice@example.com", nil, issuedAt, "")
	if GroupsFromContext(noGroups) != nil {
		t.Fatalf("nil groups must replace the old ones, got %v", GroupsFromContext(noGroups))
	}
	if AccessTokenFromContext(noGroups) != "old-token" {
		t.Fatalf("an empty access token must leave the context's, got %q", AccessTokenFromContext(noGroups))
	}
}

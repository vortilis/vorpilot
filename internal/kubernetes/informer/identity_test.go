// identity_test.go — the informer identity key and the pool's
// chosen-identity acquisition (GetOrCreateAs): the visibility gate sees the
// caller only — the build carries the chosen identity, marked as an
// informer's, so the gate is not asked about it.
package informer

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"vortilis.com/vorpilot/internal/identity"
)

// sharedTestUser stands for the user an extension's shared identities read as.
const sharedTestUser = "test:shared"

func TestIdentityKey(t *testing.T) {
	canonical := Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"b", "a"}}

	assert.Empty(t, Identity{}.Key(), "Scout's own credential keeps the hash-less key")
	assert.Equal(t, canonical.Key(),
		Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"a", "b"}}.Key(),
		"group order does not change the key")
	assert.Regexp(t, `^c:[0-9a-f]{64}$`, canonical.Key())

	distinct := []Identity{
		canonical,
		{Kind: IdentityPersonal, User: sharedTestUser, Groups: []string{"a", "b"}},
		{Kind: IdentityFull, User: sharedTestUser, Groups: []string{"a", "b"}},
		{Kind: IdentityShared, User: sharedTestUser, Groups: nil},
		{Kind: IdentityShared, User: sharedTestUser, Groups: []string{""}},
		{Kind: IdentityPersonal, User: "a", Groups: []string{"b"}},
		{Kind: IdentityPersonal, User: "ab", Groups: nil},
		{Kind: IdentityPersonal, User: "a", Groups: []string{"b", "c"}},
		{Kind: IdentityPersonal, User: "a", Groups: []string{"bc"}},
	}
	seen := map[string]int{}
	for i, id := range distinct {
		if j, dup := seen[id.Key()]; dup {
			t.Fatalf("identities %d and %d share key %s: %+v %+v", j, i, id.Key(), distinct[j], id)
		}
		seen[id.Key()] = i
	}
}

func TestIdentityContext_ReplacesTheCallersIdentity(t *testing.T) {
	caller := userCtx("alice@example.com", "dev", "mail-list")

	scout := Identity{}.Context(caller)
	assert.Empty(t, identity.UserFromContext(scout))
	assert.Empty(t, identity.GroupsFromContext(scout))

	set := Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"dev"}}.Context(caller)
	assert.Equal(t, sharedTestUser, identity.UserFromContext(set))
	assert.Equal(t, []string{"dev"}, identity.GroupsFromContext(set))
}

// The visibility gate answers for the caller; the entry is keyed by the chosen
// identity and its first build already reads as it — not as the creating
// caller with every group (a leak of the creating caller's groups).
func TestGetOrCreateAs_FirstBuildReadsAsTheChosenIdentity(t *testing.T) {
	pool, recorder := newIdentityPool(t, true)
	id := Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"dev"}}

	mi, err := pool.GetOrCreateAs(userCtx("alice@example.com", "dev", "mail-list"), "prod", "pods", "default", id)
	require.NoError(t, err)

	seen := recorder.take()
	require.Len(t, seen, 1, "only the caller is gated; the build reads as an informer identity, which the gate does not judge")
	assert.Equal(t, "alice@example.com", seen[0].user, "the visibility gate sees the caller")
	assert.Equal(t, []string{"dev", "mail-list"}, seen[0].groups, "with every group of the caller")
	build := mi.identityContext(context.Background())
	assert.True(t, identity.IsInformerIdentity(build))
	assert.Equal(t, sharedTestUser, identity.UserFromContext(build), "the build reads as the chosen identity")
	assert.Equal(t, []string{"dev"}, identity.GroupsFromContext(build))
	assert.Equal(t, InformerKey{ClusterName: "prod", ResourceType: "pods", Namespace: "default", IdentityKey: id.Key()}.String(), mi.GetKey())

	// A second caller with the same RBAC-named groups shares the entry.
	again, err := pool.GetOrCreateAs(userCtx("bob@example.com", "dev"), "prod", "pods", "default", id)
	require.NoError(t, err)
	assert.Same(t, mi, again)
}

func TestEntriesByIdentity(t *testing.T) {
	pool, _ := newIdentityPool(t, true)
	_, err := pool.GetOrCreate(context.Background(), "prod", "pods", "default")
	require.NoError(t, err)
	_, err = pool.GetOrCreateAs(userCtx("alice@example.com", "dev"), "prod", "pods", "default",
		Identity{Kind: IdentityShared, User: sharedTestUser, Groups: []string{"dev"}})
	require.NoError(t, err)
	_, err = pool.GetOrCreateAs(userCtx("alice@example.com", "dev"), "prod", "pods", "default",
		Identity{Kind: IdentityPersonal, User: "alice@example.com", Groups: []string{"dev"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"scout": 1, "shared": 1, "personal": 1}, pool.EntriesByIdentity())
}

// Only the hash-less key reads as Scout's own; a key of an unknown kind is
// never counted as one.
func TestIdentityKindLabel(t *testing.T) {
	for suffix, want := range map[string]string{
		"": "scout",
		Identity{Kind: IdentityShared, User: sharedTestUser}.Key(): "shared",
		Identity{Kind: IdentityPersonal, User: "a"}.Key():          "personal",
		Identity{Kind: IdentityFull, User: "a"}.Key():              "full",
		"x:0123": "other",
	} {
		assert.Equal(t, want, identityKindLabel(suffix), suffix)
	}
}

func TestGetOrCreateAs_ScoutIdentityIsTheHashlessEntry(t *testing.T) {
	pool, _ := newIdentityPool(t, false)

	mi, err := pool.GetOrCreateAs(context.Background(), "prod", "pods", "default", Identity{})
	require.NoError(t, err)
	plain, err := pool.GetOrCreate(context.Background(), "prod", "pods", "default")
	require.NoError(t, err)
	assert.Same(t, mi, plain)
	assert.Empty(t, mi.identityUser)
}

// callers_registry_test.go — the registry for callers: one
// scope per groups set, evaluated with the review client whatever context
// starts it, and cluster-wide decisions per caller and per groups set.
package access

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/kubernetes"

	"vortilis.com/vorpilot/internal/identity"
)

// fakeServerBackend: the groups set is keyed by its sorted names; ClientFor
// answers per caller user from callers (personal rights), the review client
// from the shared group cluster.
type fakeServerBackend struct {
	*fakeBackend
	mu           sync.Mutex
	callers      map[string]*fakeCluster
	reviewGroups [][]string
	callerCalls  atomic.Int32
	// CallerClient: calls, "user|groups" asked for, and a refusal.
	callerClientCalls atomic.Int32
	callerClientUsers []string
	callerErr         error
	// remote makes every cluster a remote one.
	remote bool
}

func (b *fakeServerBackend) IsRemoteCluster(string) bool { return b.remote }

func (b *fakeServerBackend) CallerIdentity(ctx context.Context) (string, []string, string, bool) {
	user := identity.UserFromContext(ctx)
	if user == "" {
		return "", nil, "", false
	}
	groups := append([]string(nil), identity.GroupsFromContext(ctx)...)
	sorted := append([]string(nil), groups...)
	sort.Strings(sorted)
	return "set:" + strings.Join(sorted, ","), groups, user, true
}

func (b *fakeServerBackend) ReviewClient(_ context.Context, _ string, groups []string) (kubernetes.Interface, error) {
	b.mu.Lock()
	b.reviewGroups = append(b.reviewGroups, append([]string(nil), groups...))
	b.mu.Unlock()
	return b.cluster.client(), nil
}

// SubjectGroups: the test prefix; reserved names dropped.
func (b *fakeServerBackend) SubjectGroups(groups []string) []string {
	var out []string
	for _, group := range groups {
		if name := "vorpilot:" + group; !strings.HasPrefix(name, "system:") {
			out = append(out, name)
		}
	}
	return out
}

func (b *fakeServerBackend) ClientFor(ctx context.Context, _ string) (kubernetes.Interface, error) {
	b.callerCalls.Add(1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if cluster := b.callers[identity.UserFromContext(ctx)]; cluster != nil {
		return cluster.client(), nil
	}
	return newFakeCluster().client(), nil
}

// testReviewProblem is what the fake review backend reports when the cluster
// refuses its review identity, as an extension's would.
const testReviewProblem = "the review identity is refused on this cluster"

// testSyntheticUser names no person for the fake review backend.
const testSyntheticUser = "test:review"

// ReviewProblem: a 403 refusing impersonation is the fake's configuration
// problem.
func (b *fakeServerBackend) ReviewProblem(err error) string {
	if err != nil && strings.Contains(err.Error(), "cannot impersonate") {
		return testReviewProblem
	}
	return ""
}

// Synthetic: the fake's review identity names no person.
func (b *fakeServerBackend) Synthetic(user string) bool { return user == testSyntheticUser }

// CallerClient answers from callers like ClientFor; callerErr
// refuses it, as a client that would not impersonate is refused.
func (b *fakeServerBackend) CallerClient(_ context.Context, _, user string, groups []string) (kubernetes.Interface, error) {
	b.callerClientCalls.Add(1)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.callerClientUsers = append(b.callerClientUsers, user+"|"+strings.Join(groups, ","))
	if b.callerErr != nil {
		return nil, b.callerErr
	}
	if cluster := b.callers[user]; cluster != nil {
		return cluster.client(), nil
	}
	return newFakeCluster().client(), nil
}

func newServerTestRegistry(t *testing.T, group *fakeCluster, cfg Config) (*Registry, *fakeServerBackend) {
	registry, backend, _ := newServerTestRegistryWithBindings(t, group, nil, cfg)
	return registry, backend
}

// newServerTestRegistryWithBindings: a Server registry over a static source
// holding bindings (namespace → name → subjects, testing_helpers.go); the
// source is returned for its knobs.
func newServerTestRegistryWithBindings(t *testing.T, group *fakeCluster, bindings testBindings, cfg Config) (*Registry, *fakeServerBackend, *staticSource) {
	t.Helper()
	backend := &fakeServerBackend{
		fakeBackend: &fakeBackend{cluster: group, contextNS: "default", callbacks: map[string]func(){}},
		callers:     map[string]*fakeCluster{},
	}
	registry, source := newStaticRegistry(backend, cfg, testLogger(t))
	for namespace, names := range bindings {
		for name, subjects := range names {
			source.put(namespace, name, subjects...)
		}
	}
	t.Cleanup(registry.Stop)
	return registry, backend, source
}

// testBindings: namespace ("" — cluster-wide) → binding name → subjects (a
// Group name as impersonated, or user(name)).
type testBindings map[string]map[string][]string

func user(name string) string { return "user:" + name }

// attachCount is how many times scopes attached to the source.
func (s *staticSource) attachCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attaches
}

// refsOf is clusterID's attachments and subject holds now.
func (s *staticSource) refsOf(clusterID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refs[clusterID]
}

func as(user string, groups ...string) context.Context {
	return identity.ContextWithIdentity(context.Background(), user, groups)
}

func TestServerRegistry_OneScopePerGroupsSet(t *testing.T) {
	registry, _ := newServerTestRegistry(t, newFakeCluster(), Config{})
	alice, releaseAlice := registry.Acquire(as("alice@example.com", "team-a", "dev"), "c1")
	defer releaseAlice()
	bob, releaseBob := registry.Acquire(as("bob@example.com", "dev", "team-a"), "c1")
	defer releaseBob()
	carol, releaseCarol := registry.Acquire(as("carol@example.com", "team-b"), "c1")
	defer releaseCarol()
	if alice == nil || alice != bob {
		t.Fatal("callers with the same groups set share one scope")
	}
	if carol == nil || carol == alice {
		t.Fatal("another groups set gets its own scope")
	}
	if scope, release := registry.Acquire(context.Background(), "c1"); scope != nil {
		release()
		t.Fatal("a call Scout does not impersonate gets no scope")
	}
}

// An evaluation started from a background context — the TTL refresh,
// followScope, the namespace list — reviews with the scope's groups, never as
// the caller or as Scout.
func TestServerRegistry_EvaluationUsesTheScopeGroupsWhateverStartsIt(t *testing.T) {
	registry, backend := newServerTestRegistry(t, newFakeCluster(), Config{})
	scope, release := registry.Acquire(as("alice@example.com", "team-a"), "c1")
	defer release()
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatalf("View: %v", err)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.reviewGroups) == 0 {
		t.Fatal("the evaluation did not use the review client")
	}
	for _, groups := range backend.reviewGroups {
		if len(groups) != 1 || groups[0] != "team-a" {
			t.Fatalf("review client groups = %v, want [team-a]", groups)
		}
	}
	if calls := backend.callerCalls.Load(); calls != 0 {
		t.Fatalf("the evaluation used a caller's client %d times", calls)
	}
}

// Two callers of one groups set with different personal rights get their own
// answers: the cache is keyed by the caller of each call.
func TestServerRegistry_ClusterWideListIsPerCaller(t *testing.T) {
	registry, backend := newServerTestRegistry(t, newFakeCluster(), Config{})
	personal := newFakeCluster()
	personal.clusterWide["list/pods"] = true
	personal.clusterWide["watch/pods"] = true
	backend.callers["alice@example.com"] = personal
	aliceCtx, bobCtx := as("alice@example.com", "team-a"), as("bob@example.com", "team-a")
	scope, release := registry.Acquire(aliceCtx, "c1")
	defer release()

	if allowed, known := scope.ClusterWideList(aliceCtx, podsGVR); !allowed || !known {
		t.Fatalf("alice (personal right) = %v %v, want allowed", allowed, known)
	}
	if allowed, known := scope.ClusterWideList(bobCtx, podsGVR); allowed || !known {
		t.Fatalf("bob (same groups, no personal right) = %v %v, want refused", allowed, known)
	}
	if allowed, _ := scope.ClusterWideList(aliceCtx, podsGVR); !allowed {
		t.Fatal("alice's cached answer must stay hers")
	}
}

func TestServerRegistry_GroupWideListUsesTheReviewClient(t *testing.T) {
	group := newFakeCluster()
	group.clusterWide["list/pods"] = true
	group.clusterWide["watch/pods"] = true
	registry, backend := newServerTestRegistry(t, group, Config{})
	scope, release := registry.Acquire(as("alice@example.com", "admins"), "c1")
	defer release()
	if allowed, known := scope.GroupWideList(context.Background(), podsGVR); !allowed || !known {
		t.Fatalf("group right = %v %v, want allowed", allowed, known)
	}
	if allowed, known := scope.GroupWideList(context.Background(), secretsGVR); allowed || !known {
		t.Fatalf("secrets = %v %v, want refused", allowed, known)
	}
	if calls := backend.callerCalls.Load(); calls != 0 {
		t.Fatalf("a groups-set decision used a caller's client %d times", calls)
	}
	reviews := group.accessReviews.Load()
	scope.GroupWideList(context.Background(), podsGVR)
	if group.accessReviews.Load() != reviews {
		t.Fatal("the groups-set decision must be cached")
	}
}

func TestServerRegistry_IgnoresHints(t *testing.T) {
	registry, _ := newServerTestRegistry(t, newFakeCluster(), Config{})
	registry.SetHints("c1", []string{"team-b"})
	if hints := registry.Hints("c1"); len(hints) != 0 {
		t.Fatalf("hints = %v; a Server registry keeps none by design", hints)
	}
	if !registry.ForCallers() {
		t.Fatal("NewGrantedRegistry is a registry for callers")
	}
	var none *Registry
	if none.ForCallers() || NewRegistry(&fakeBackend{}, Config{}, nil).ForCallers() {
		t.Fatal("a nil registry and one of Scout's own credential are not for callers")
	}
}

// TestRegistry_SyntheticUsersAndReviewProblem: the review backend decides
// which users name no person and which failure is a configuration problem; a
// registry of Scout's own credential has neither.
func TestRegistry_SyntheticUsersAndReviewProblem(t *testing.T) {
	registry, _ := newServerTestRegistry(t, newFakeCluster(), Config{})
	if !registry.syntheticUser("") || !registry.syntheticUser(testSyntheticUser) || registry.syntheticUser("alice@example.com") {
		t.Fatal("synthetic users: empty and the backend's own, never a person")
	}
	refused := errors.New(`User "scout" cannot impersonate resource "users"`)
	if registry.reviewProblem(refused) != testReviewProblem || registry.reviewProblem(errors.New("timeout")) != "" ||
		registry.reviewProblem(nil) != "" {
		t.Fatal("review problem: only the backend's configuration problem")
	}
	own := NewRegistry(&fakeBackend{}, Config{}, nil)
	if own.syntheticUser(testSyntheticUser) || own.reviewProblem(refused) != "" {
		t.Fatal("a registry of Scout's own credential has no synthetic users or review problems")
	}
}

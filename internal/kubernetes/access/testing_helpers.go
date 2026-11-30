// testing_helpers.go — a registry for callers over fixed grants, for tests:
// a static GrantSource stands for an extension's, so the
// subscription and service tests drive a callers' scope and informer identities
// without one, and this package's tests drive the engine through the source's
// knobs. Not used by production code (the boundary test pins it to tests).
package access

import (
	"context"
	"sort"
	"strings"
	"sync"

	"vortilis.com/vorpilot/internal/identity"
	"vortilis.com/vorpilot/internal/kubernetes/informer"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// TestSharedUser is the user the static source's shared informer identities
// read as (an extension names its own). For tests only.
const TestSharedUser = "test:shared"

// CallerFacingMessage rewrites a refusal of TestSharedUser into words about
// the caller's groups, as an extension's source does for its own user.
func (s *staticSource) CallerFacingMessage(message string) string {
	return strings.ReplaceAll(message, `User "`+TestSharedUser+`"`, "Your groups")
}

// NewGrantedRegistryForTesting returns a registry for callers whose grants are
// bindings: namespace → the subjects bound there; namespace "" is a
// cluster-wide grant. A subject is a Group name as the caller credential maps
// it (prefix included), or "user:<name>" for a User subject. For tests only.
func NewGrantedRegistryForTesting(backend ReviewBackend, bindings map[string][]string, cfg Config, logger *logpkg.Logger) *Registry {
	registry, test := NewMutableGrantedRegistryForTesting(backend, cfg, logger)
	for namespace, names := range bindings {
		test.Set(namespace, names...)
	}
	return registry
}

// TestBindings changes the grants of a registry from
// NewMutableGrantedRegistryForTesting while it serves (rekey tests).
type TestBindings struct{ source *staticSource }

// NewMutableGrantedRegistryForTesting is NewGrantedRegistryForTesting whose
// grants change through the returned TestBindings. For tests only.
func NewMutableGrantedRegistryForTesting(backend ReviewBackend, cfg Config, logger *logpkg.Logger) (*Registry, *TestBindings) {
	registry, source := newStaticRegistry(backend, cfg, logger)
	return registry, &TestBindings{source: source}
}

// Set makes namespace's one binding name subjects (as
// NewGrantedRegistryForTesting reads them); namespace "" is a cluster-wide
// one. Held clusters see the change shortly after, as from a real source.
func (b *TestBindings) Set(namespace string, names ...string) {
	b.source.put(namespace, "binding-"+namespace, names...)
}

// newStaticRegistry returns a registry for callers over a new static source.
func newStaticRegistry(backend ReviewBackend, cfg Config, logger *logpkg.Logger) (*Registry, *staticSource) {
	source := &staticSource{backend: backend, bindings: map[string]staticBinding{}, refs: map[string]int{}}
	registry := NewGrantedRegistry(backend, func(_ Config, changed func(string, GrantsChange)) GrantSource {
		source.mu.Lock()
		source.changed = changed
		source.mu.Unlock()
		return source
	}, cfg, logger)
	return registry, source
}

// staticSource is a GrantSource over bindings kept in memory, the same for
// every cluster. Changes reach the registry and the listeners asynchronously,
// in order, as a real source's debounced reports do.
type staticSource struct {
	backend ReviewBackend

	mu        sync.Mutex
	changed   func(clusterID string, change GrantsChange)
	listeners []func(clusterID string, change SubjectsChange)
	// bindings by "namespace/name"; gen and clusterGen move with a change of
	// who the namespaces' and the cluster-wide ones name.
	bindings        map[string]staticBinding
	gen, clusterGen int64
	// refs: attached scopes and subject holds per cluster; only held
	// clusters hear of changes. attaches counts Attach calls.
	refs      map[string]int
	attaches  int
	forgotten []string
	stopped   bool

	// Knobs for this package's tests, set before use or under mu.
	// problem: Candidates answers it. failure: Candidates fails with it.
	// pending: until closed, the first read is not in — Candidates and
	// CallerGrants wait for it within their ctx. clusterWidePending: the
	// cluster-wide grants are not read yet (CallerGrants counts none).
	problem            string
	failure            error
	pending            chan struct{}
	clusterWidePending bool

	queueMu  sync.Mutex
	queue    []func()
	draining bool
}

type staticBinding struct {
	namespace     string
	groups, users map[string]struct{}
}

var _ GrantSource = (*staticSource)(nil)

// put makes the binding namespace/name name subjects (a Group name, or
// "user:<name>"); none removes it.
func (s *staticSource) put(namespace, name string, subjects ...string) {
	next := staticBinding{namespace: namespace, groups: map[string]struct{}{}, users: map[string]struct{}{}}
	for _, subject := range subjects {
		if user, ok := strings.CutPrefix(subject, "user:"); ok {
			next.users[user] = struct{}{}
		} else {
			next.groups[subject] = struct{}{}
		}
	}
	key := namespace + "/" + name
	s.mu.Lock()
	previous, existed := s.bindings[key]
	if (!existed && len(subjects) == 0) ||
		(existed && sameSet(previous.groups, next.groups) && sameSet(previous.users, next.users)) {
		s.mu.Unlock()
		return
	}
	if len(subjects) == 0 {
		delete(s.bindings, key)
	} else {
		s.bindings[key] = next
	}
	if namespace == "" {
		s.clusterGen++
	} else {
		s.gen++
	}
	change := GrantsChange{ClusterWide: namespace == "", Groups: map[string]struct{}{}, Users: map[string]struct{}{},
		Namespaces: map[string]struct{}{namespace: {}}}
	for _, entry := range []staticBinding{previous, next} {
		addAll(change.Groups, entry.groups)
		addAll(change.Users, entry.users)
	}
	s.reportLocked(change)
	s.mu.Unlock()
}

// remove deletes the binding namespace/name.
func (s *staticSource) remove(namespace, name string) { s.put(namespace, name) }

// reportLocked queues change for every held cluster. Requires s.mu.
func (s *staticSource) reportLocked(change GrantsChange) {
	changed := s.changed
	listeners := make([]func(string, SubjectsChange), len(s.listeners))
	copy(listeners, s.listeners)
	subjects := SubjectsChange{ClusterWide: change.ClusterWide, All: change.All, Namespaces: sortedSet(change.Namespaces),
		Groups: sortedSet(change.Groups), Users: sortedSet(change.Users)}
	for clusterID, refs := range s.refs {
		if refs <= 0 {
			continue
		}
		s.enqueue(func() {
			if !change.FirstFill || change.All {
				for _, listener := range listeners {
					listener(clusterID, subjects)
				}
			}
			if changed != nil {
				changed(clusterID, change)
			}
		})
	}
}

// enqueue runs report after the ones queued before it, on one goroutine.
func (s *staticSource) enqueue(report func()) {
	s.queueMu.Lock()
	s.queue = append(s.queue, report)
	start := !s.draining
	s.draining = true
	s.queueMu.Unlock()
	if start {
		go s.drain()
	}
}

func (s *staticSource) drain() {
	for {
		s.queueMu.Lock()
		if len(s.queue) == 0 {
			s.draining = false
			s.queueMu.Unlock()
			return
		}
		report := s.queue[0]
		s.queue = s.queue[1:]
		s.queueMu.Unlock()
		report()
	}
}

// take counts one reference on clusterID; the release is idempotent.
func (s *staticSource) take(clusterID string) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return noRelease
	}
	s.refs[clusterID]++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.refs[clusterID]--
			s.mu.Unlock()
		})
	}
}

func (s *staticSource) Attach(clusterID string) func() {
	s.mu.Lock()
	s.attaches++
	s.mu.Unlock()
	return s.take(clusterID)
}

func (s *staticSource) HoldSubjects(clusterID string) func() { return s.take(clusterID) }

// awaitRead waits within ctx for the first read (pending closed).
func (s *staticSource) awaitRead(ctx context.Context) error {
	s.mu.Lock()
	pending := s.pending
	s.mu.Unlock()
	if pending == nil {
		return nil
	}
	select {
	case <-pending:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *staticSource) Candidates(ctx context.Context, _ string, subjects []string, limit int) (Candidates, error) {
	if err := s.awaitRead(ctx); err != nil {
		return Candidates{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return Candidates{}, s.failure
	}
	if s.problem != "" {
		return Candidates{Problem: s.problem}, nil
	}
	own := map[string]struct{}{}
	shared := map[string]struct{}{}
	for _, binding := range s.bindings {
		if binding.namespace == "" {
			continue
		}
		for _, subject := range subjects {
			if _, named := binding.groups[subject]; !named {
				continue
			}
			if subject == authenticatedGroup {
				shared[binding.namespace] = struct{}{}
			} else {
				own[binding.namespace] = struct{}{}
			}
		}
	}
	out := Candidates{SharedOnly: map[string]bool{}}
	for namespace := range shared {
		if _, mine := own[namespace]; !mine {
			out.SharedOnly[namespace] = true
		}
	}
	addAll(own, shared)
	out.Names = sortedSet(own)
	if limit > 0 && len(out.Names) > limit {
		out.Names, out.Truncated = out.Names[:limit], true
	}
	return out, nil
}

func (s *staticSource) CallerGrants(ctx context.Context, _, user string, limit int) (CallerGrants, bool) {
	if s.awaitRead(ctx) != nil {
		return CallerGrants{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.problem != "" || s.failure != nil {
		return CallerGrants{}, false // grants that cannot be read serve no layer
	}
	own := map[string]struct{}{}
	var grants CallerGrants
	for _, binding := range s.bindings {
		if _, named := binding.users[user]; !named {
			continue
		}
		if binding.namespace == "" {
			grants.ClusterWide = !s.clusterWidePending
		} else {
			own[binding.namespace] = struct{}{}
		}
	}
	grants.Names = sortedSet(own)
	if limit > 0 && len(grants.Names) > limit {
		grants.Names, grants.Truncated = grants.Names[:limit], true
	}
	return grants, true
}

func (s *staticSource) Forget(clusterID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forgotten = append(s.forgotten, clusterID)
}

func (s *staticSource) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
}

func (s *staticSource) SubjectsGenerationOf(clusterID string) SubjectsGeneration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refs[clusterID] <= 0 {
		return SubjectsGeneration{}
	}
	return SubjectsGeneration{Namespaced: s.gen, ClusterWide: s.clusterGen}
}

func (s *staticSource) OnSubjectsChanged(listener func(clusterID string, change SubjectsChange)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, listener)
}

// InformerIdentity is an extension's rule over the static
// bindings: the caller's groups named in namespace's or the cluster-wide
// bindings, as the caller when a binding names the caller itself.
func (s *staticSource) InformerIdentity(ctx context.Context, clusterID, namespace string) (informer.Identity, IdentityDecision, error) {
	_, groups, user, ok := s.backend.CallerIdentity(ctx)
	if !ok {
		return informer.Identity{}, IdentityDecision{}, nil
	}
	s.mu.Lock()
	if s.refs[clusterID] <= 0 {
		s.mu.Unlock()
		return informer.Identity{}, IdentityDecision{}, ErrSubjectsUnavailable
	}
	named, users := map[string]struct{}{}, map[string]struct{}{}
	for _, binding := range s.bindings {
		if binding.namespace == "" || (namespace != "" && binding.namespace == namespace) {
			addAll(named, binding.groups)
			addAll(users, binding.users)
		}
	}
	decision := IdentityDecision{Generation: SubjectsGeneration{Namespaced: s.gen, ClusterWide: s.clusterGen}}
	s.mu.Unlock()
	relevant := make([]string, 0, len(groups))
	for _, group := range groups {
		for _, name := range s.backend.SubjectGroups([]string{group}) {
			if _, ok := named[name]; ok && !strings.HasPrefix(name, identity.KubernetesReservedPrefix) {
				relevant = append(relevant, group)
			}
		}
	}
	sort.Strings(relevant)
	if _, personal := users[user]; personal {
		return informer.Identity{Kind: informer.IdentityPersonal, User: user, Groups: relevant}, decision, nil
	}
	return informer.Identity{Kind: informer.IdentityShared, User: TestSharedUser, Groups: relevant}, decision, nil
}

func addAll(into, from map[string]struct{}) {
	for name := range from {
		into[name] = struct{}{}
	}
}

func sameSet(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for name := range a {
		if _, ok := b[name]; !ok {
			return false
		}
	}
	return true
}

func sortedSet(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// scope_test.go — unit suite for access.Registry/Scope on a fake
// clientset whose reactors answer SelfSubjectRulesReview, SelfSubjectAccessReview
// and namespace reads from a per-test RBAC table.
package access

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

var (
	podsGVR    = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	secretsGVR = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
)

func readRule(resources ...string) authorizationv1.ResourceRule {
	return authorizationv1.ResourceRule{Verbs: []string{"get", "list", "watch"}, APIGroups: []string{""}, Resources: resources}
}

// fakeCluster is the RBAC a test caller has.
type fakeCluster struct {
	mu            sync.Mutex
	existing      map[string]bool                           // namespaces that exist
	rules         map[string][]authorizationv1.ResourceRule // per namespace
	clusterRules  []authorizationv1.ResourceRule            // cluster-wide bindings: in every namespace's review
	incomplete    map[string]bool
	clusterWide   map[string]bool // "verb/resource" allowed cluster-wide
	nsAccess      map[string]bool // namespaces whose object the caller may GET
	canListNS     bool
	probe         map[string]bool // "ns/verb/resource" answered by SSAR in a namespace
	rulesReviews  atomic.Int32
	accessReviews atomic.Int32
	// rulesErr fails every rules review; failRules fails those of a namespace
	// (the baseline's random namespace is never in it); accessErr fails every
	// access review.
	rulesErr  error
	failRules map[string]bool
	accessErr error
	// failBaseline fails the baseline review only; listErr fails the namespace
	// list of a caller who may list.
	failBaseline bool
	listErr      error
	// getErr fails the namespace GET of a namespace the caller may read.
	getErr error
	// block, when set, holds every rules review until it is closed; blocked
	// signals that one is held.
	block   chan struct{}
	blocked chan struct{}
	// accessBlock, when set, holds every access review until it is closed;
	// accessBlocked signals that one is held (decision races).
	accessBlock   chan struct{}
	accessBlocked chan struct{}
}

// blockReviews holds rules reviews until release is closed.
func (f *fakeCluster) blockReviews(release chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.block = release
	f.blocked = make(chan struct{}, 1)
}

// waitBlocked waits until a rules review is held.
func (f *fakeCluster) waitBlocked(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	blocked := f.blocked
	f.mu.Unlock()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("no evaluation started")
	}
}

func newFakeCluster() *fakeCluster {
	return &fakeCluster{
		existing: map[string]bool{"team-a": true, "team-b": true, "team-c": true},
		rules: map[string][]authorizationv1.ResourceRule{
			"team-a": {readRule("pods", "secrets", "configmaps")},
			"team-b": {readRule("pods", "configmaps")},
		},
		incomplete:  map[string]bool{},
		clusterWide: map[string]bool{},
		nsAccess:    map[string]bool{"team-a": true},
		probe:       map[string]bool{},
	}
}

func (f *fakeCluster) client() kubernetes.Interface {
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "selfsubjectrulesreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		f.rulesReviews.Add(1)
		f.mu.Lock()
		block, blocked := f.block, f.blocked
		f.mu.Unlock()
		if block != nil {
			select {
			case blocked <- struct{}{}:
			default:
			}
			<-block
		}
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.rulesErr != nil {
			return true, nil, f.rulesErr
		}
		if f.failRules[review.Spec.Namespace] ||
			(f.failBaseline && strings.HasPrefix(review.Spec.Namespace, "vorp-access-baseline")) {
			return true, nil, errors.New("review failed")
		}
		review.Status.ResourceRules = append(append([]authorizationv1.ResourceRule(nil), f.rules[review.Spec.Namespace]...), f.clusterRules...)
		review.Status.Incomplete = f.incomplete[review.Spec.Namespace]
		return true, review, nil
	})
	client.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		f.accessReviews.Add(1)
		f.mu.Lock()
		accessBlock, accessBlocked := f.accessBlock, f.accessBlocked
		f.mu.Unlock()
		if accessBlock != nil {
			select {
			case accessBlocked <- struct{}{}:
			default:
			}
			<-accessBlock
		}
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		attrs := review.Spec.ResourceAttributes
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.accessErr != nil {
			return true, nil, f.accessErr
		}
		if attrs.Namespace == "" {
			review.Status.Allowed = f.clusterWide[attrs.Verb+"/"+attrs.Resource] ||
				(attrs.Resource == "namespaces" && f.canListNS)
		} else {
			review.Status.Allowed = f.probe[attrs.Namespace+"/"+attrs.Verb+"/"+attrs.Resource]
		}
		return true, review, nil
	})
	client.PrependReactor("list", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.canListNS {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, "", nil)
		}
		if f.listErr != nil {
			return true, nil, f.listErr
		}
		list := &corev1.NamespaceList{}
		for name := range f.existing {
			list.Items = append(list.Items, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
		}
		return true, list, nil
	})
	client.PrependReactor("get", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
		name := action.(clienttesting.GetAction).GetName()
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.nsAccess[name] {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, name, nil)
		}
		if f.getErr != nil {
			return true, nil, f.getErr
		}
		if !f.existing[name] {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, name)
		}
		return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, ResourceVersion: "7"}}, nil
	})
	return client
}

type fakeBackend struct {
	cluster    *fakeCluster
	contextNS  string
	mu         sync.Mutex
	callbacks  map[string]func()
	unregister int
	removed    map[string]bool // clusters no longer in the kubeconfig
	// clientGate, when set, holds ClientFor until closed; it then returns
	// clientErr as it was when the call began.
	clientGate chan struct{}
	clientErr  error
	// clientCalls counts ClientFor: one per Desktop evaluation run.
	clientCalls atomic.Int32
}

func (b *fakeBackend) HasCluster(clusterID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.removed[clusterID]
}

func (b *fakeBackend) ClientFor(context.Context, string) (kubernetes.Interface, error) {
	b.clientCalls.Add(1)
	b.mu.Lock()
	gate, err := b.clientGate, b.clientErr
	b.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if err != nil {
		return nil, err
	}
	return b.cluster.client(), nil
}
func (b *fakeBackend) ContextNamespace(string) string { return b.contextNS }
func (b *fakeBackend) RegisterInvalidation(clusterID, id string, fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.callbacks[clusterID+":"+id] = fn
}
func (b *fakeBackend) UnregisterInvalidation(clusterID, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.callbacks, clusterID+":"+id)
	b.unregister++
}
func (b *fakeBackend) invalidate(clusterID string) {
	b.mu.Lock()
	fn := b.callbacks[clusterID+":"+invalidationCallbackID]
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func testLogger(t *testing.T) *logpkg.Logger {
	t.Helper()
	logger, err := logpkg.New(&logpkg.Config{Level: "ERROR", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	return logger
}

func newTestRegistry(t *testing.T, cluster *fakeCluster, cfg Config) (*Registry, *fakeBackend) {
	t.Helper()
	backend := &fakeBackend{cluster: cluster, contextNS: "team-a", callbacks: map[string]func(){}}
	registry := NewRegistry(backend, cfg, testLogger(t))
	t.Cleanup(registry.Stop)
	return registry, backend
}

// acquire takes the caller's scope of cluster for the rest of the test.
func acquire(t *testing.T, registry *Registry, cluster string) *Scope {
	t.Helper()
	scope, release := registry.Acquire(context.Background(), cluster)
	t.Cleanup(release)
	return scope
}

func stateOf(view View, name string) (NamespaceAccess, bool) {
	for _, ns := range view.Namespaces {
		if ns.Name == name {
			return ns, true
		}
	}
	return NamespaceAccess{}, false
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestScope_LimitedCallerUsesContextAndHints(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{})
	registry.SetHints("c1", []string{"team-b", "team-c"})
	scope := acquire(t, registry, "c1")

	view, err := scope.View(context.Background())
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if !view.Limited || view.ContextNamespace != "team-a" || len(view.Namespaces) != 3 {
		t.Fatalf("view = %+v", view)
	}
	a, _ := stateOf(view, "team-a")
	b, _ := stateOf(view, "team-b")
	c, _ := stateOf(view, "team-c")
	if a.State != StateAccessible || !a.FromContext || a.Object == nil {
		t.Fatalf("team-a = %+v, want accessible from context with its object", a)
	}
	if b.State != StateAccessible || !b.Hinted || b.Object != nil {
		t.Fatalf("team-b = %+v, want accessible, hinted, no object (GET refused)", b)
	}
	if c.State != StateNoAccess {
		t.Fatalf("team-c = %+v, want no access", c)
	}

	pods, truncated, err := scope.NamespacesFor(context.Background(), podsGVR)
	if err != nil || truncated || !equal(pods, []string{"team-a", "team-b"}) {
		t.Fatalf("pods namespaces = %v (truncated %v, err %v)", pods, truncated, err)
	}
	secrets, _, _ := scope.NamespacesFor(context.Background(), secretsGVR)
	if !equal(secrets, []string{"team-a"}) {
		t.Fatalf("secrets namespaces = %v, want [team-a]", secrets)
	}
}

func TestScope_CallerListingNamespacesGetsAllCandidates(t *testing.T) {
	cluster := newFakeCluster()
	cluster.canListNS = true
	cluster.nsAccess = map[string]bool{"team-a": true, "team-b": true, "team-c": true}
	registry, _ := newTestRegistry(t, cluster, Config{})
	view, err := acquire(t, registry, "c1").View(context.Background())
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if view.Limited || len(view.Namespaces) != 3 {
		t.Fatalf("view = %+v, want unlimited with all 3 namespaces", view)
	}
	c, _ := stateOf(view, "team-c")
	if c.State != StateNoAccess || c.Object == nil {
		t.Fatalf("team-c = %+v, want no access with its object", c)
	}
}

func TestRuleSet_ReadableNeedsListAndWatchOnTheCollection(t *testing.T) {
	gvr := podsGVR
	if (ruleSet{{Verbs: []string{"list"}, APIGroups: []string{""}, Resources: []string{"pods"}}}).readable(gvr) {
		t.Fatal("list without watch is not readable")
	}
	if (ruleSet{{Verbs: []string{"list", "watch"}, APIGroups: []string{""}, Resources: []string{"pods"}, ResourceNames: []string{"one"}}}).readable(gvr) {
		t.Fatal("a rule limited to resourceNames grants no collection")
	}
	if !(ruleSet{{Verbs: []string{"list"}, APIGroups: []string{"*"}, Resources: []string{"*"}}, {Verbs: []string{"watch"}, APIGroups: []string{""}, Resources: []string{"pods"}}}).readable(gvr) {
		t.Fatal("list and watch from two rules, with wildcards, are readable")
	}
	if (ruleSet{{Verbs: []string{"create"}, APIGroups: []string{"authorization.k8s.io"}, Resources: []string{"selfsubjectrulesreviews"}}}).readsWorkloads() {
		t.Fatal("self-reviews alone do not make a namespace accessible")
	}
}

// A cluster role on cluster-scoped kinds shows up in every namespace's rules
// review; it must not make a namespace — or one that does not exist —
// accessible. A namespaced kind does.
func TestRuleSet_OnlyNamespacedKindsMakeANamespaceAccessible(t *testing.T) {
	clusterScoped := ruleSet{{Verbs: []string{"get", "list", "watch"}, APIGroups: []string{"", "storage.k8s.io"},
		Resources: []string{"nodes", "persistentvolumes", "storageclasses"}}}
	if clusterScoped.readsWorkloads() {
		t.Fatal("rights on cluster-scoped kinds alone do not make a namespace accessible")
	}
	deployments := append(clusterScoped, authorizationv1.ResourceRule{
		Verbs: []string{"list", "watch"}, APIGroups: []string{"apps"}, Resources: []string{"deployments"},
	})
	if !deployments.readsWorkloads() {
		t.Fatal("reading deployments makes the namespace accessible")
	}
}

func TestScope_ClusterRoleOnClusterKindsDoesNotOpenEveryNamespace(t *testing.T) {
	cluster := newFakeCluster()
	cluster.clusterRules = []authorizationv1.ResourceRule{
		{Verbs: []string{"get", "list", "watch"}, APIGroups: []string{""}, Resources: []string{"nodes"}},
	}
	registry, _ := newTestRegistry(t, cluster, Config{})
	registry.SetHints("c1", []string{"nope"})
	view, err := acquire(t, registry, "c1").View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if nope, _ := stateOf(view, "nope"); nope.State != StateNoAccess {
		t.Fatalf("nope = %+v, want no access despite a cluster role on nodes", nope)
	}
	if a, _ := stateOf(view, "team-a"); a.State != StateAccessible {
		t.Fatalf("team-a = %+v, want accessible", a)
	}
}

// A namespace where a binding grants only a CRD is one the caller works in
// (the cluster-wide baseline does not have that rule), and the CRD's table
// includes it.
func TestScope_NamespaceWithOnlyACRDRoleIsUsable(t *testing.T) {
	cluster := newFakeCluster()
	workflows := schema.GroupVersionResource{Group: "argoproj.io", Version: "v1alpha1", Resource: "workflows"}
	cluster.rules["team-x"] = []authorizationv1.ResourceRule{
		{Verbs: []string{"get", "list", "watch"}, APIGroups: []string{"argoproj.io"}, Resources: []string{"workflows"}},
	}
	cluster.clusterRules = []authorizationv1.ResourceRule{
		{Verbs: []string{"list", "watch"}, APIGroups: []string{"storage.k8s.io"}, Resources: []string{"storageclasses"}},
	}
	registry, _ := newTestRegistry(t, cluster, Config{})
	registry.SetHints("c1", []string{"team-x"})
	scope := acquire(t, registry, "c1")
	view, err := scope.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := stateOf(view, "team-x"); x.State != StateAccessible {
		t.Fatalf("team-x = %+v, want accessible through its own binding on workflows", x)
	}
	got, _, err := scope.NamespacesFor(context.Background(), workflows)
	if err != nil || !equal(got, []string{"team-x"}) {
		t.Fatalf("NamespacesFor(workflows) = %v (err %v), want [team-x]", got, err)
	}
	if pods, _, _ := scope.NamespacesFor(context.Background(), podsGVR); containsName(pods, "team-x") {
		t.Fatalf("team-x has no pods right: %v", pods)
	}
}

// A run overtaken by a change of inputs is cancelled, and a waiter moves on to
// the current run at once instead of waiting for it.
func TestScope_OvertakenEvaluationIsCancelled(t *testing.T) {
	cluster := newFakeCluster()
	release := make(chan struct{})
	cluster.blockReviews(release)
	registry, _ := newTestRegistry(t, cluster, Config{})
	scope := acquire(t, registry, "c1")
	go func() { _, _ = scope.View(context.Background()) }()
	cluster.waitBlocked(t)

	scope.mu.Lock()
	first := scope.inFlight
	scope.mu.Unlock()
	registry.SetHints("c1", []string{"team-b"})
	scope.mu.Lock()
	cancelled := first != nil && first.epoch != scope.epoch
	scope.mu.Unlock()
	if !cancelled {
		t.Fatal("the run in flight must be marked overtaken")
	}
	close(release)
	view, err := scope.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b, ok := stateOf(view, "team-b"); !ok || !b.Hinted {
		t.Fatalf("view = %+v, want the hints set during the overtaken run", view.Namespaces)
	}
}

// A manual refresh overtaken by new hints still clears the pins with the next
// installed evaluation.
func TestScope_RefreshPinClearingSurvivesBeingOvertaken(t *testing.T) {
	cluster := newFakeCluster()
	registry, _ := newTestRegistry(t, cluster, Config{})
	registry.SetHints("c1", []string{"team-b"})
	scope := acquire(t, registry, "c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	scope.ReportForbidden("team-b", podsGVR)

	release := make(chan struct{})
	cluster.blockReviews(release)
	refreshed := make(chan error, 1)
	go func() { refreshed <- scope.Refresh(context.Background()) }()
	cluster.waitBlocked(t)
	registry.SetHints("c1", []string{"team-b", "team-c"}) // overtakes the refresh
	close(release)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	pods, _, err := scope.NamespacesFor(context.Background(), podsGVR)
	if err != nil || !equal(pods, []string{"team-a", "team-b"}) {
		t.Fatalf("pods = %v (err %v): the refresh asked to clear the pin on team-b", pods, err)
	}
}

func TestScope_IncompleteRulesFallBackToAccessReview(t *testing.T) {
	cluster := newFakeCluster()
	cluster.incomplete["team-c"] = true
	cluster.probe["team-c/list/pods"] = true
	cluster.probe["team-c/watch/pods"] = true
	registry, _ := newTestRegistry(t, cluster, Config{})
	registry.SetHints("c1", []string{"team-c"})
	scope := acquire(t, registry, "c1")

	for i := 0; i < 3; i++ {
		pods, _, err := scope.NamespacesFor(context.Background(), podsGVR)
		if err != nil || !equal(pods, []string{"team-a", "team-c"}) {
			t.Fatalf("pods namespaces = %v (err %v), want team-a and the probed team-c", pods, err)
		}
	}
	before := cluster.accessReviews.Load()
	_, _, _ = scope.NamespacesFor(context.Background(), podsGVR)
	if cluster.accessReviews.Load() != before {
		t.Fatal("access-review answers must be cached for the evaluation")
	}
}

func TestScope_ClusterWideList(t *testing.T) {
	cluster := newFakeCluster()
	cluster.clusterWide["list/configmaps"] = true
	cluster.clusterWide["watch/configmaps"] = true
	registry, _ := newTestRegistry(t, cluster, Config{})
	scope := acquire(t, registry, "c1")
	configmaps := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}

	if allowed, known := scope.ClusterWideList(context.Background(), configmaps); !allowed || !known {
		t.Fatalf("configmaps cluster-wide = (%v, %v), want allowed", allowed, known)
	}
	if allowed, known := scope.ClusterWideList(context.Background(), podsGVR); allowed || !known {
		t.Fatalf("pods cluster-wide = (%v, %v), want refused", allowed, known)
	}
	calls := cluster.accessReviews.Load()
	scope.ClusterWideList(context.Background(), podsGVR)
	if cluster.accessReviews.Load() != calls {
		t.Fatal("cluster-wide decisions must be cached")
	}
}

func TestScope_ReportForbiddenPinsUntilManualRefresh(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{})
	registry.SetHints("c1", []string{"team-b"})
	scope := acquire(t, registry, "c1")
	notified := make(chan struct{}, 8)
	cancel := scope.Subscribe(func() { notified <- struct{}{} })
	defer cancel()
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	drain(notified)

	scope.ReportForbidden("team-b", podsGVR)
	waitNotified(t, notified)
	pods, _, _ := scope.NamespacesFor(context.Background(), podsGVR)
	if !equal(pods, []string{"team-a"}) {
		t.Fatalf("pods after a pinned refusal = %v, want [team-a]", pods)
	}
	registry.SetHints("c1", []string{"team-b"}) // the same hints: nothing re-evaluated
	if pods, _, _ := scope.NamespacesFor(context.Background(), podsGVR); !equal(pods, []string{"team-a"}) {
		t.Fatalf("the pin must hold until a refresh: %v", pods)
	}
	if err := scope.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pods, _, _ := scope.NamespacesFor(context.Background(), podsGVR); !equal(pods, []string{"team-a", "team-b"}) {
		t.Fatalf("a manual refresh clears the pin: %v", pods)
	}
}

// The same hints again (every resubscription of the namespaces stream sends
// them) re-evaluate nothing; a different set does.
func TestRegistry_SameHintsChangeNothing(t *testing.T) {
	cluster := newFakeCluster()
	registry, _ := newTestRegistry(t, cluster, Config{})
	registry.SetHints("c1", []string{"team-b"})
	scope := acquire(t, registry, "c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	reviews := cluster.rulesReviews.Load()
	registry.SetHints("c1", []string{"team-b"})
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cluster.rulesReviews.Load() != reviews {
		t.Fatal("the same hints must not re-evaluate")
	}
	registry.SetHints("c1", []string{"team-b", "team-c"})
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cluster.rulesReviews.Load() == reviews {
		t.Fatal("new hints must re-evaluate")
	}
}

// A caller that leaves while the evaluation runs (a closed stream, a short poll
// budget) does not install a failed evaluation for everyone.
func TestScope_CallerCancellationDoesNotPoisonTheEvaluation(t *testing.T) {
	cluster := newFakeCluster()
	release := make(chan struct{})
	cluster.blockReviews(release)
	registry, _ := newTestRegistry(t, cluster, Config{})
	registry.SetHints("c1", []string{"team-b"})
	scope := acquire(t, registry, "c1")

	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := scope.View(ctx)
		errs <- err
	}()
	cluster.waitBlocked(t)
	cancel()
	if err := <-errs; err == nil {
		t.Fatal("the cancelled caller must get its own error")
	}
	close(release)

	view, err := scope.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b, ok := stateOf(view, "team-b"); !ok || b.State != StateAccessible {
		t.Fatalf("team-b = %+v; the evaluation the cancelled caller started must finish normally", b)
	}
}

// Hints set while an evaluation runs overtake it: the stale result is not
// installed and the next one includes them.
func TestScope_HintsDuringEvaluationOvertakeIt(t *testing.T) {
	cluster := newFakeCluster()
	release := make(chan struct{})
	cluster.blockReviews(release)
	registry, _ := newTestRegistry(t, cluster, Config{})
	scope := acquire(t, registry, "c1")

	views := make(chan View, 1)
	go func() {
		view, _ := scope.View(context.Background())
		views <- view
	}()
	cluster.waitBlocked(t)
	registry.SetHints("c1", []string{"team-b"}) // while the first evaluation runs
	close(release)

	view := <-views
	if b, ok := stateOf(view, "team-b"); !ok || !b.Hinted {
		t.Fatalf("view = %+v; the evaluation overtaken by new hints must not be the one served", view.Namespaces)
	}
}

// A subscriber stuck in its callback (a stream send waiting on its timeout)
// holds back no other subscriber, and changes during its call coalesce into one
// more call.
func TestScope_SlowSubscriberHoldsBackNoOther(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{})
	scope := acquire(t, registry, "c1")
	// Read first, as the real callers do: subscribing to a scope with no
	// evaluation would start one, and its install is one more call.
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var slowCalls atomic.Int32
	slowEntered := make(chan struct{}, 8)
	cancelSlow := scope.Subscribe(func() {
		slowCalls.Add(1)
		slowEntered <- struct{}{}
		<-release
	})
	defer cancelSlow()
	fast := make(chan struct{}, 8)
	cancelFast := scope.Subscribe(func() { fast <- struct{}{} })
	defer cancelFast()

	scope.ReportForbidden("team-a", podsGVR)
	waitNotified(t, fast)
	// The slow one must be inside its first call before the next changes: a kick it
	// has not picked up yet would rightly absorb them, and it would be called once.
	waitNotified(t, slowEntered)
	scope.ReportForbidden("team-b", podsGVR)
	waitNotified(t, fast) // the slow one is still inside its first call
	scope.ReportForbidden("team-c", podsGVR)
	waitNotified(t, fast)

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for slowCalls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := slowCalls.Load(); got != 2 {
		t.Fatalf("slow subscriber called %d times, want 2 (the changes during its call coalesce)", got)
	}
}

// The TTL timer fires while a manual refresh runs, yields to it, and the
// refresh fails (exec credentials unavailable, say): background refreshes
// still go on.
func TestScope_TimerSurvivesAFailingRunItYieldedTo(t *testing.T) {
	cluster := newFakeCluster()
	registry, backend := newTestRegistry(t, cluster, Config{RefreshTTL: 80 * time.Millisecond})
	scope := acquire(t, registry, "c1")
	cancel := scope.Subscribe(func() {}) // listened to: the timer refreshes, not drops
	defer cancel()
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}

	gate := make(chan struct{})
	backend.mu.Lock()
	backend.clientGate, backend.clientErr = gate, errors.New("exec credentials unavailable")
	backend.mu.Unlock()
	refreshed := make(chan error, 1)
	go func() { refreshed <- scope.Refresh(context.Background()) }()
	time.Sleep(200 * time.Millisecond) // the timer fires (twice) while the refresh is held

	backend.mu.Lock()
	backend.clientGate, backend.clientErr = nil, nil
	backend.mu.Unlock()
	reviews := cluster.rulesReviews.Load()
	close(gate)
	if err := <-refreshed; err == nil {
		t.Fatal("the held refresh was set up to fail")
	}
	deadline := time.Now().Add(2 * time.Second)
	for cluster.rulesReviews.Load() == reviews {
		if time.Now().After(deadline) {
			t.Fatal("no background refresh after the failed run: the TTL timer was lost")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A subscriber that comes after the idle drop, whose own evaluation fails, is
// not left without a TTL: the refresh comes and installs once the credentials
// work again.
func TestScope_SubscriberAfterIdleDropKeepsItsTTLWhenTheRunFails(t *testing.T) {
	registry, backend := newTestRegistry(t, newFakeCluster(), Config{RefreshTTL: time.Hour})
	scope := acquire(t, registry, "c1")
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	scope.mu.Lock()
	scope.retry.idleAt = time.Now()
	scope.mu.Unlock()
	scope.onTimer() // the idle drop: nobody subscribed yet
	backend.mu.Lock()
	backend.clientErr = errors.New("exec credentials unavailable")
	backend.mu.Unlock()
	notified := make(chan struct{}, 8)
	cancel := scope.Subscribe(func() { notified <- struct{}{} })
	defer cancel()
	deadline := time.Now().Add(3 * time.Second)
	for {
		scope.mu.Lock()
		failed, armed := scope.inFlight == nil && scope.eval == nil, scope.timer != nil && !scope.retry.retryAt.IsZero()
		scope.mu.Unlock()
		if failed {
			if !armed {
				t.Fatal("the subscriber's evaluation failed and left no retry")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the subscriber's evaluation never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}

	backend.mu.Lock()
	backend.clientErr = nil
	backend.mu.Unlock()
	scope.mu.Lock()
	scope.retry.retryAt = time.Now()
	scope.mu.Unlock()
	scope.onTimer() // the retry it armed
	waitNotified(t, notified)
	scope.mu.Lock()
	installed := scope.eval != nil
	scope.mu.Unlock()
	if !installed {
		t.Fatal("the TTL refresh did not install")
	}
}

// A late caller does not bring back the scope of a cluster that left the
// kubeconfig.
func TestRegistry_NoScopeForARemovedCluster(t *testing.T) {
	registry, backend := newTestRegistry(t, newFakeCluster(), Config{})
	if acquire(t, registry, "c1") == nil {
		t.Fatal("a kubeconfig cluster gets a scope")
	}
	backend.mu.Lock()
	backend.removed = map[string]bool{"c1": true}
	backend.mu.Unlock()
	registry.Forget("c1")
	if acquire(t, registry, "c1") != nil {
		t.Fatal("a removed cluster must not get its scope back")
	}
	backend.mu.Lock()
	callbacks := len(backend.callbacks)
	backend.mu.Unlock()
	if callbacks != 0 {
		t.Fatalf("%d invalidation callbacks left for a removed cluster", callbacks)
	}
}

func TestScope_InvalidationResetsAndNotifies(t *testing.T) {
	cluster := newFakeCluster()
	registry, backend := newTestRegistry(t, cluster, Config{})
	scope := acquire(t, registry, "c1")
	notified := make(chan struct{}, 8)
	cancel := scope.Subscribe(func() { notified <- struct{}{} })
	defer cancel()
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	drain(notified)
	reviews := cluster.rulesReviews.Load()

	backend.invalidate("c1")
	waitNotified(t, notified)
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	if cluster.rulesReviews.Load() == reviews {
		t.Fatal("an invalidated scope must re-evaluate on next use")
	}
	if hints := registry.Hints("c1"); hints != nil {
		t.Fatalf("hints = %v; invalidation must not invent any", hints)
	}
}

func TestRegistry_ForgetDropsScopeAndHints(t *testing.T) {
	registry, backend := newTestRegistry(t, newFakeCluster(), Config{})
	registry.SetHints("c1", []string{"team-b"})
	first := acquire(t, registry, "c1")
	registry.Forget("c1")
	if registry.Hints("c1") != nil {
		t.Fatal("Forget must drop the hints")
	}
	if backend.unregister != 1 {
		t.Fatalf("invalidation callback unregistered %d times, want 1", backend.unregister)
	}
	if acquire(t, registry, "c1") == first {
		t.Fatal("Forget must drop the scope")
	}
}

func TestScope_TruncatesAfterIntersection(t *testing.T) {
	cluster := newFakeCluster()
	cluster.rules["team-c"] = []authorizationv1.ResourceRule{readRule("pods")}
	cluster.rules["team-d"] = []authorizationv1.ResourceRule{readRule("pods")}
	registry, _ := newTestRegistry(t, cluster, Config{MaxNamespaces: 2})
	registry.SetHints("c1", []string{"aaa-none", "team-b", "team-c", "team-d"})
	pods, truncated, err := acquire(t, registry, "c1").NamespacesFor(context.Background(), podsGVR)
	if err != nil || !truncated || len(pods) != 2 {
		t.Fatalf("pods = %v truncated=%v err=%v, want 2 of the 4 readable, truncated", pods, truncated, err)
	}
	for _, name := range pods {
		if name == "aaa-none" {
			t.Fatal("an unreadable namespace must not take a slot (cap after intersection)")
		}
	}
}

// TestScope_ReadableNamespacesIsNotCut: the cut bounds watches; a filter of
// data already read (PVCs) must see every readable namespace.
func TestScope_ReadableNamespacesIsNotCut(t *testing.T) {
	cluster := newFakeCluster()
	cluster.rules["team-c"] = []authorizationv1.ResourceRule{readRule("pods")}
	cluster.rules["team-d"] = []authorizationv1.ResourceRule{readRule("pods")}
	registry, _ := newTestRegistry(t, cluster, Config{MaxNamespaces: 2})
	registry.SetHints("c1", []string{"aaa-none", "team-b", "team-c", "team-d"})
	scope := acquire(t, registry, "c1")
	all, err := scope.ReadableNamespaces(context.Background(), podsGVR)
	if err != nil || len(all) != 4 {
		t.Fatalf("readable = %v err=%v, want the context namespace and the 3 readable hints, uncut", all, err)
	}
	for _, name := range all {
		if name == "aaa-none" {
			t.Fatal("an unreadable namespace must not be listed")
		}
	}
	cut, truncated, _ := scope.NamespacesFor(context.Background(), podsGVR)
	if !truncated || len(cut) != 2 || cut[0] != all[0] || cut[1] != all[1] {
		t.Fatalf("NamespacesFor = %v, want the first 2 of %v", cut, all)
	}
}

func TestRegistry_CallerScopedForOwnCredential(t *testing.T) {
	registry, _ := newTestRegistry(t, newFakeCluster(), Config{})
	if !registry.CallerScoped(context.Background()) {
		t.Fatal("the Desktop kubeconfig user always reads under its own identity")
	}
	var none *Registry
	if none.CallerScoped(context.Background()) {
		t.Fatal("no registry: the caller reads as Scout")
	}
}

func TestScope_IdleEvaluationIsDropped(t *testing.T) {
	cluster := newFakeCluster()
	registry, _ := newTestRegistry(t, cluster, Config{RefreshTTL: 50 * time.Millisecond})
	registry.SetHints("c1", []string{"team-b"})
	scope := acquire(t, registry, "c1")
	cancel := scope.Subscribe(func() {})
	if _, err := scope.View(context.Background()); err != nil {
		t.Fatal(err)
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for {
		scope.mu.Lock()
		dropped := scope.eval == nil
		scope.mu.Unlock()
		if dropped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("an idle scope kept its evaluation")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if hints := registry.Hints("c1"); !equal(hints, []string{"team-b"}) {
		t.Fatalf("hints = %v; dropping the evaluation must keep them", hints)
	}
}

func TestRegistry_NilIsInert(t *testing.T) {
	var registry *Registry
	if acquire(t, registry, "c1") != nil {
		t.Fatal("a nil registry has no scopes")
	}
	registry.SetHints("c1", []string{"a"})
	registry.Forget("c1")
	registry.Stop()
	if registry.Hints("c1") != nil || registry.Config().MaxNamespaces != 50 {
		t.Fatal("a nil registry reports defaults and no hints")
	}
}

func drain(ch chan struct{}) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func waitNotified(t *testing.T, ch chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("subscriber was not notified")
	}
}

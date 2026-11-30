// scope_callers.go — what a registry for callers adds to a Scope: the
// evaluation of a groups set and the stale marks grant changes put on it.
//
// Candidates come from the extension's grants (grants.go), not from listing
// namespaces: a limited caller cannot list them, and Scout's own list must not
// leak into what the caller sees. The reviews run with the extension's review
// client for the set's groups; an incomplete answer is not taken as access. A
// configuration the review client cannot work around (ReviewBackend.
// ReviewProblem), or grants that cannot be read at all, is a successful
// evaluation with no namespaces and a Problem, so the client can say why; a
// review that answered nothing at all is an error the caller retries.
package access

import (
	"context"
	"errors"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
)

// errEvaluationIncomplete: no candidate could be reviewed (every one Unknown) —
// a transient failure, not an answer.
var errEvaluationIncomplete = errors.New("access review answered for none of the namespaces; try again")

// computeForCallers evaluates a groups set's scope. No Scope lock is held.
func (s *Scope) computeForCallers(ctx context.Context, client kubernetes.Interface) (*evaluation, error) {
	cfg := s.registry.cfg
	// The baseline review first: it also tells whether the cluster lets the
	// review client act as its review identity at all.
	baselineCtx, cancel := context.WithTimeout(ctx, cfg.SingleTimeout)
	baseline, _, baselineErr := rulesReview(baselineCtx, client, baselineNamespace())
	cancel()
	if problem := s.registry.reviewProblem(baselineErr); problem != "" {
		return problemEvaluation(problem), nil
	}
	// Attached from the first evaluation, the cluster-wide grants too — they
	// are read by the time the callers' layers need them.
	if !s.registry.attachSource(s) {
		return nil, errScopeStopped
	}
	found, err := s.registry.source.Candidates(ctx, s.clusterID, s.subjects, cfg.MaxCandidates)
	if err != nil {
		return nil, err
	}
	if found.Problem != "" {
		return problemEvaluation(found.Problem), nil
	}
	candidates, sharedOnly, truncated := found.Names, found.SharedOnly, found.Truncated

	var baselineKeys map[string]struct{}
	if baselineErr == nil {
		baselineKeys = baseline.keys()
	}
	eval := newEvaluation(View{
		Limited:          true,
		Truncated:        truncated,
		UnlistedNoAccess: baselineErr == nil && !baseline.readsWorkloads(),
	}, len(candidates))
	eval.health.whole = baselineErr != nil
	eval.health.slow = authFailure(baselineErr)
	results := s.inspectAll(ctx, client, eval, candidates, baselineKeys, func(access *NamespaceAccess) {
		access.Shared = sharedOnly[access.Name]
	})
	if len(results) > 0 && allUnknown(results) {
		return nil, incompleteError(eval.health)
	}
	eval.view.Namespaces = results
	return eval, nil
}

// IsTemporary reports an evaluation failure worth retrying (every namespace
// unknown, the grants failing for now) — the RPC answers UNAVAILABLE.
func IsTemporary(err error) bool {
	return errors.Is(err, errEvaluationIncomplete) || errors.Is(err, ErrSourceUnavailable) ||
		errors.Is(err, errPersonalUnavailable)
}

func problemEvaluation(problem string) *evaluation {
	return newEvaluation(View{Limited: true, Problem: problem}, 0)
}

func allUnknown(results []NamespaceAccess) bool {
	for _, access := range results {
		if access.State != StateUnknown {
			return false
		}
	}
	return true
}

// CallerMayListNamespaces reports whether the caller in ctx may list
// namespaces across the cluster — by its groups set's right or its own. An
// unknown answer counts as no: the client then shows the scope's namespaces.
func (s *Scope) CallerMayListNamespaces(ctx context.Context) bool {
	namespacesGVR := schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}
	if s.registry.ForCallers() {
		if allowed, known := s.GroupWideList(ctx, namespacesGVR); known && allowed {
			return true
		}
	}
	allowed, known := s.ClusterWideList(ctx, namespacesGVR)
	return known && allowed
}

// clusterBindingsChanged: ClusterRoleBindings changed. Naming the
// set's groups (or every scope: grants readable again) — the cluster-wide
// decisions go, the set's evaluation (its states and UnlistedNoAccess come
// from cluster-wide rules) and every layer are marked stale. Naming users —
// their own decisions go and their layers are marked stale.
func (s *Scope) clusterBindingsChanged(users map[string]struct{}, setTouched bool) {
	if setTouched {
		s.mu.Lock()
		s.dropDecisionsLocked()
		s.mu.Unlock()
		s.markStale(nil, true)
	}
	s.dropCallerDecisions(users)
	s.personalBindingsChanged(users, nil, false, setTouched, true)
}

// clusterBindingsFilled: the cluster-wide grants' first read is in — cached
// decisions may predate what they name, and callers read without them so far;
// every subscriber reads again (by design: no re-evaluation of the set
// for it; the window before the first read is a known limitation).
func (s *Scope) clusterBindingsFilled() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.dropDecisionsLocked()
	subscribers := s.subscriberList()
	s.mu.Unlock()
	notify(subscribers)
}

// markStale: RoleBindings naming this scope's groups changed in namespaces.
// A scope followed by someone refreshes in the background without dropping or
// overtaking anything — the current evaluation keeps serving, and a mark that
// arrives while one runs gets one more run after it, so a steady stream of
// changes cannot keep every result from being installed. The
// pins of those namespaces go with the first evaluation that saw the change.
// A scope nobody follows drops its evaluation, as when idle —
// without cancelling one in flight, whose waiters get its result.
// all: the change concerns every namespace (cluster-wide rules,
// grants read afresh) — no state seen before it may be carried over.
func (s *Scope) markStale(namespaces []string, all bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	s.staleSeq++
	for _, namespace := range namespaces {
		s.unpin[namespace] = s.staleSeq
	}
	if all {
		s.globalMarkSeq = s.staleSeq
	}
	if len(s.subscribers) == 0 {
		s.eval = nil
		return
	}
	if s.inFlight == nil {
		s.startLocked(context.Background(), false)
	}
}

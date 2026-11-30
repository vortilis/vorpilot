// auth_wildcard_test.go contains unit tests for wildcard resource/apiGroup
// propagation in aggregatePermissions() and resolveWildcardVerbs().
//
// Tests verify that verbs from wildcard rules (*/* , group/* , */resource)
// are correctly propagated into matching specific entries, fixing the bug
// where wildcard and specific entries stayed isolated in the aggregated result.
//
// Existing verb-wildcard test (TestAggregatePermissions_WildcardHandling)
// remains in auth_test.go — these tests cover resource/apiGroup wildcards.
//
// Added: 2026-02-21 (Wildcard Aggregation Fix)
// Updated: 2026-02-21 (Per-Namespace Wildcard Propagation — resolveWildcardVerbs tests)
package service

import (
	"context"
	"sort"
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"

	authorizationv1 "k8s.io/api/authorization/v1"
)

// --- Test helpers for wildcard tests ---

// ruleMap converts ResourceRules slice to map keyed by "apiGroup/resource"
func ruleMap(rules []*pbv1.ResourceRule) map[string]*pbv1.ResourceRule {
	m := make(map[string]*pbv1.ResourceRule, len(rules))
	for _, r := range rules {
		if len(r.ApiGroups) > 0 && len(r.Resources) > 0 {
			key := r.ApiGroups[0] + "/" + r.Resources[0]
			m[key] = r
		}
	}
	return m
}

// assertVerbsContain checks that rule at key contains all expected verbs
func assertVerbsContain(t *testing.T, rules map[string]*pbv1.ResourceRule, key string, expected []string) {
	t.Helper()
	rule, ok := rules[key]
	if !ok {
		t.Errorf("Expected rule for key %q, not found in result", key)
		return
	}
	verbSet := make(map[string]bool, len(rule.Verbs))
	for _, v := range rule.Verbs {
		verbSet[v] = true
	}
	// Verb "*" contains all
	if verbSet["*"] {
		return
	}
	for _, v := range expected {
		if !verbSet[v] {
			t.Errorf("Key %q: expected verb %q in %v", key, v, rule.Verbs)
		}
	}
}

// assertVerbsExact checks that rule at key has exactly the expected verbs
func assertVerbsExact(t *testing.T, rules map[string]*pbv1.ResourceRule, key string, expected []string) {
	t.Helper()
	rule, ok := rules[key]
	if !ok {
		t.Errorf("Expected rule for key %q, not found in result", key)
		return
	}
	got := make([]string, len(rule.Verbs))
	copy(got, rule.Verbs)
	want := make([]string, len(expected))
	copy(want, expected)
	sort.Strings(got)
	sort.Strings(want)
	if len(got) != len(want) {
		t.Errorf("Key %q: verb count mismatch: got %v, want %v", key, got, want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("Key %q: verbs mismatch: got %v, want %v", key, got, want)
			return
		}
	}
}

// ============================================================================
// Wildcard resource/apiGroup propagation tests
// ============================================================================

func TestAggregatePermissions_GlobalWildcardPropagation(t *testing.T) {
	svc := newTestAuthService(t)

	// */* with read verbs + specific resources with write verbs
	// Expected: specific entries get merged verbs from */*
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get", "list", "watch"},
				ApiGroups: []string{"*"},
				Resources: []string{"*"},
			},
			{
				Verbs:     []string{"patch"},
				ApiGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
			{
				Verbs:     []string{"delete"},
				ApiGroups: []string{""},
				Resources: []string{"pods"},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, map[string]*pbv1.PermissionSet{})

	// Find specific rules and verify merged verbs
	rules := ruleMap(result.ResourceRules)

	// apps/deployments should have get,list,watch (from */*) + patch (own)
	assertVerbsContain(t, rules, "apps/deployments",
		[]string{"get", "list", "watch", "patch"})

	// /pods should have get,list,watch (from */*) + delete (own)
	assertVerbsContain(t, rules, "/pods",
		[]string{"get", "list", "watch", "delete"})

	// */* should remain in result
	if _, ok := rules["*/*"]; !ok {
		t.Error("Expected */* entry to remain in result")
	}
}

func TestAggregatePermissions_ApiGroupWildcardPropagation(t *testing.T) {
	svc := newTestAuthService(t)

	// apps/* with read verbs + apps/deployments with write verb
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get", "list"},
				ApiGroups: []string{"apps"},
				Resources: []string{"*"},
			},
			{
				Verbs:     []string{"patch"},
				ApiGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, map[string]*pbv1.PermissionSet{})
	rules := ruleMap(result.ResourceRules)

	// apps/deployments should have get,list (from apps/*) + patch (own)
	assertVerbsContain(t, rules, "apps/deployments",
		[]string{"get", "list", "patch"})

	// apps/* should NOT propagate to other apiGroups
	// (no /pods entry should exist)
}

func TestAggregatePermissions_ResourceWildcardPropagation(t *testing.T) {
	svc := newTestAuthService(t)

	// */pods with read verb + /pods with write verb
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get"},
				ApiGroups: []string{"*"},
				Resources: []string{"pods"},
			},
			{
				Verbs:     []string{"delete"},
				ApiGroups: []string{""},
				Resources: []string{"pods"},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, map[string]*pbv1.PermissionSet{})
	rules := ruleMap(result.ResourceRules)

	// /pods should have get (from */pods) + delete (own)
	assertVerbsContain(t, rules, "/pods",
		[]string{"get", "delete"})
}

func TestAggregatePermissions_VerbWildcardPropagation(t *testing.T) {
	svc := newTestAuthService(t)

	// */* with verb "*" + specific resource with specific verbs
	// Expected: specific entry gets ["*"] (verb wildcard supersedes)
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"*"},
				ApiGroups: []string{"*"},
				Resources: []string{"*"},
			},
			{
				Verbs:     []string{"patch"},
				ApiGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, map[string]*pbv1.PermissionSet{})
	rules := ruleMap(result.ResourceRules)

	// apps/deployments should have ["*"] (from */* verb wildcard)
	assertVerbsContain(t, rules, "apps/deployments", []string{"*"})
}

func TestAggregatePermissions_CombinedWildcardLevels(t *testing.T) {
	svc := newTestAuthService(t)

	// All three wildcard levels + specific entry
	// Expected: specific entry gets verbs from all three wildcards
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get"},
				ApiGroups: []string{"*"},
				Resources: []string{"*"},
			},
			{
				Verbs:     []string{"list"},
				ApiGroups: []string{"apps"},
				Resources: []string{"*"},
			},
			{
				Verbs:     []string{"watch"},
				ApiGroups: []string{"*"},
				Resources: []string{"deployments"},
			},
			{
				Verbs:     []string{"delete"},
				ApiGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, map[string]*pbv1.PermissionSet{})
	rules := ruleMap(result.ResourceRules)

	// apps/deployments should have: get (*/*) + list (apps/*) + watch (*/deployments) + delete (own)
	assertVerbsContain(t, rules, "apps/deployments",
		[]string{"get", "list", "watch", "delete"})
}

func TestAggregatePermissions_NoWildcards_Regression(t *testing.T) {
	svc := newTestAuthService(t)

	// No wildcards — behavior unchanged
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get"},
				ApiGroups: []string{""},
				Resources: []string{"pods"},
			},
			{
				Verbs:     []string{"list"},
				ApiGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, map[string]*pbv1.PermissionSet{})

	// Should have exactly 2 rules, no cross-contamination
	if len(result.ResourceRules) != 2 {
		t.Fatalf("Expected 2 rules, got %d", len(result.ResourceRules))
	}

	rules := ruleMap(result.ResourceRules)

	assertVerbsExact(t, rules, "/pods", []string{"get"})
	assertVerbsExact(t, rules, "apps/deployments", []string{"list"})
}

func TestAggregatePermissions_FullBugReportScenario(t *testing.T) {
	svc := newTestAuthService(t)

	// Exact scenario from bug report: readonly-all + write-specific
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			// readonly-all: apiGroups=["*"], resources=["*"], verbs=[get,list,watch]
			{
				Verbs:     []string{"get", "list", "watch"},
				ApiGroups: []string{"*"},
				Resources: []string{"*"},
			},
			// write-specific: apps/deployments → patch
			{
				Verbs:     []string{"patch"},
				ApiGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
			// write-specific: /pods → delete
			{
				Verbs:     []string{"delete"},
				ApiGroups: []string{""},
				Resources: []string{"pods"},
			},
			// write-specific: batch/cronjobs → patch,delete
			{
				Verbs:     []string{"patch", "delete"},
				ApiGroups: []string{"batch"},
				Resources: []string{"cronjobs"},
			},
			// write-specific: batch/jobs → patch,delete
			{
				Verbs:     []string{"patch", "delete"},
				ApiGroups: []string{"batch"},
				Resources: []string{"jobs"},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, map[string]*pbv1.PermissionSet{})
	rules := ruleMap(result.ResourceRules)

	// Verify expected from bug report table
	assertVerbsContain(t, rules, "apps/deployments",
		[]string{"get", "list", "watch", "patch"})
	assertVerbsContain(t, rules, "/pods",
		[]string{"get", "list", "watch", "delete"})
	assertVerbsContain(t, rules, "batch/cronjobs",
		[]string{"get", "list", "watch", "patch", "delete"})
	assertVerbsContain(t, rules, "batch/jobs",
		[]string{"get", "list", "watch", "patch", "delete"})
}

// ============================================================================
// Per-namespace: resolveWildcardVerbs + getPermissionsForNamespace tests
// ============================================================================

func TestResolveWildcardVerbs_Basic(t *testing.T) {
	perms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get", "list", "watch"},
				ApiGroups: []string{"*"},
				Resources: []string{"*"},
			},
			{
				Verbs:     []string{"patch"},
				ApiGroups: []string{"apps"},
				Resources: []string{"deployments"},
			},
		},
	}

	resolveWildcardVerbs(perms)
	rules := ruleMap(perms.ResourceRules)

	assertVerbsContain(t, rules, "apps/deployments",
		[]string{"get", "list", "watch", "patch"})

	// */* preserved
	if _, ok := rules["*/*"]; !ok {
		t.Error("Expected */* entry to remain")
	}
}

func TestResolveWildcardVerbs_NilAndEmpty(t *testing.T) {
	// nil — no panic
	resolveWildcardVerbs(nil)

	// empty rules — no panic
	perms := &pbv1.PermissionSet{}
	resolveWildcardVerbs(perms)
	if len(perms.ResourceRules) != 0 {
		t.Errorf("Expected empty rules, got %d", len(perms.ResourceRules))
	}
}

func TestResolveWildcardVerbs_ResourceNamesDropped(t *testing.T) {
	perms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:         []string{"delete"},
				ApiGroups:     []string{""},
				Resources:     []string{"pods"},
				ResourceNames: []string{"my-pod"},
			},
		},
	}

	resolveWildcardVerbs(perms)
	rules := ruleMap(perms.ResourceRules)

	rule, ok := rules["/pods"]
	if !ok {
		t.Fatal("Expected /pods rule")
	}
	if len(rule.ResourceNames) != 0 {
		t.Errorf("Expected ResourceNames dropped, got %v", rule.ResourceNames)
	}
}

func TestResolveWildcardVerbs_MultiApiGroupRule(t *testing.T) {
	// K8s can return rules with multiple apiGroups/resources in one entry
	perms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get"},
				ApiGroups: []string{"*"},
				Resources: []string{"*"},
			},
			{
				Verbs:     []string{"patch"},
				ApiGroups: []string{"apps", "batch"},
				Resources: []string{"deployments", "jobs"},
			},
		},
	}

	resolveWildcardVerbs(perms)
	rules := ruleMap(perms.ResourceRules)

	// All 4 combinations should have get (from */*) + patch
	assertVerbsContain(t, rules, "apps/deployments", []string{"get", "patch"})
	assertVerbsContain(t, rules, "apps/jobs", []string{"get", "patch"})
	assertVerbsContain(t, rules, "batch/deployments", []string{"get", "patch"})
	assertVerbsContain(t, rules, "batch/jobs", []string{"get", "patch"})
}

func TestGetPermissionsForNamespace_ReturnsResolvedPermissions(t *testing.T) {
	svc := newTestAuthService(t)

	// Mock: returns wildcard + specific rules (like real K8s would)
	// Uses mockAuthorizationReviewer from auth_test.go
	mock := &mockAuthorizationReviewer{
		result: &authorizationv1.SelfSubjectRulesReview{
			Status: authorizationv1.SubjectRulesReviewStatus{
				ResourceRules: []authorizationv1.ResourceRule{
					{
						Verbs:     []string{"get", "list"},
						APIGroups: []string{"*"},
						Resources: []string{"*"},
					},
					{
						Verbs:     []string{"patch"},
						APIGroups: []string{"apps"},
						Resources: []string{"deployments"},
					},
				},
			},
		},
	}

	result, err := svc.getPermissionsForNamespace(context.Background(), mock, "default")
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	rules := ruleMap(result.ResourceRules)

	// apps/deployments should have resolved verbs (get,list from */* + patch)
	assertVerbsContain(t, rules, "apps/deployments",
		[]string{"get", "list", "patch"})
}

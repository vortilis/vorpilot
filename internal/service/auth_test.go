// Package service contains gRPC service implementations.
//
// auth_test.go contains unit tests for AuthService internal functions:
// - aggregatePermissions() - merging permissions from cluster + namespaces
// - mergeVerbs() - verb deduplication and wildcard handling
// - getPermissionsForNamespace() - K8s to Proto conversion (mock-based)
//
// Integration tests against a real K8s cluster cover the rest.
package service

import (
	"context"
	"fmt"
	"sort"
	"testing"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
	logpkg "vortilis.com/vorpilot/pkg/logger"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ============================================================================
// Unit tests for aggregatePermissions()
// ============================================================================

func TestAggregatePermissions_EmptyInput(t *testing.T) {
	svc := newTestAuthService(t)

	// Input: clusterPerms=nil, nsPermissions=empty map
	result := svc.aggregatePermissions(nil, map[string]*pbv1.PermissionSet{})

	// Assert: returns empty PermissionSet (no rules)
	if result == nil {
		t.Fatal("Expected non-nil PermissionSet")
	}
	if len(result.ResourceRules) != 0 {
		t.Errorf("Expected empty ResourceRules, got %d", len(result.ResourceRules))
	}
	if result.Incomplete {
		t.Error("Expected Incomplete=false for empty input")
	}
}

func TestAggregatePermissions_ClusterOnly(t *testing.T) {
	svc := newTestAuthService(t)

	// Input: clusterPerms with one rule, nsPermissions=empty map
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get", "list"},
				ApiGroups: []string{""},
				Resources: []string{"pods"},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, map[string]*pbv1.PermissionSet{})

	// Assert: returns same rule (no aggregation needed)
	if len(result.ResourceRules) != 1 {
		t.Fatalf("Expected 1 rule, got %d", len(result.ResourceRules))
	}
	rule := result.ResourceRules[0]
	assertStringSliceEqual(t, rule.Verbs, []string{"get", "list"})
	assertStringSliceEqual(t, rule.ApiGroups, []string{""})
	assertStringSliceEqual(t, rule.Resources, []string{"pods"})
}

func TestAggregatePermissions_DuplicateVerbs(t *testing.T) {
	svc := newTestAuthService(t)

	// Input: clusterPerms with ["get", "list"], nsPermissions["ns1"] with ["get", "watch"]
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get", "list"},
				ApiGroups: []string{""},
				Resources: []string{"pods"},
			},
		},
	}
	nsPermissions := map[string]*pbv1.PermissionSet{
		"ns1": {
			ResourceRules: []*pbv1.ResourceRule{
				{
					Verbs:     []string{"get", "watch"},
					ApiGroups: []string{""},
					Resources: []string{"pods"},
				},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, nsPermissions)

	// Assert: aggregated verbs = ["get", "list", "watch"] (deduplicated)
	if len(result.ResourceRules) != 1 {
		t.Fatalf("Expected 1 rule (same apiGroup/resource merged), got %d", len(result.ResourceRules))
	}
	verbs := result.ResourceRules[0].Verbs
	sort.Strings(verbs)
	expected := []string{"get", "list", "watch"}
	sort.Strings(expected)
	assertStringSliceEqual(t, verbs, expected)
}

func TestAggregatePermissions_WildcardHandling(t *testing.T) {
	svc := newTestAuthService(t)

	// Input: clusterPerms with ["get"], nsPermissions["ns1"] with ["*"]
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get"},
				ApiGroups: []string{""},
				Resources: []string{"pods"},
			},
		},
	}
	nsPermissions := map[string]*pbv1.PermissionSet{
		"ns1": {
			ResourceRules: []*pbv1.ResourceRule{
				{
					Verbs:     []string{"*"},
					ApiGroups: []string{""},
					Resources: []string{"pods"},
				},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, nsPermissions)

	// Assert: aggregated verbs = ["*"] (wildcard supersedes specific)
	if len(result.ResourceRules) != 1 {
		t.Fatalf("Expected 1 rule, got %d", len(result.ResourceRules))
	}
	assertStringSliceEqual(t, result.ResourceRules[0].Verbs, []string{"*"})
}

func TestAggregatePermissions_IncompleteFlag(t *testing.T) {
	svc := newTestAuthService(t)

	// Input: nsPermissions["ns1"] with incomplete=true
	clusterPerms := &pbv1.PermissionSet{
		ResourceRules: []*pbv1.ResourceRule{
			{
				Verbs:     []string{"get"},
				ApiGroups: []string{""},
				Resources: []string{"pods"},
			},
		},
		Incomplete: false,
	}
	nsPermissions := map[string]*pbv1.PermissionSet{
		"ns1": {
			ResourceRules: []*pbv1.ResourceRule{
				{
					Verbs:     []string{"list"},
					ApiGroups: []string{""},
					Resources: []string{"pods"},
				},
			},
			Incomplete: true, // This should propagate
		},
	}

	result := svc.aggregatePermissions(clusterPerms, nsPermissions)

	// Assert: aggregated.incomplete = true (preserved from any source)
	if !result.Incomplete {
		t.Error("Expected Incomplete=true when any source has Incomplete=true")
	}
}

func TestAggregatePermissions_MultipleResources(t *testing.T) {
	svc := newTestAuthService(t)

	// Test aggregation across different apiGroup/resource combinations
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
	nsPermissions := map[string]*pbv1.PermissionSet{
		"ns1": {
			ResourceRules: []*pbv1.ResourceRule{
				{
					Verbs:     []string{"watch"},
					ApiGroups: []string{""},
					Resources: []string{"pods"},
				},
			},
		},
	}

	result := svc.aggregatePermissions(clusterPerms, nsPermissions)

	// Should have 2 rules: /pods and apps/deployments
	if len(result.ResourceRules) != 2 {
		t.Fatalf("Expected 2 rules, got %d", len(result.ResourceRules))
	}

	// Find pods rule and check merged verbs
	var podsRule *pbv1.ResourceRule
	for _, r := range result.ResourceRules {
		if len(r.Resources) > 0 && r.Resources[0] == "pods" {
			podsRule = r
			break
		}
	}
	if podsRule == nil {
		t.Fatal("Expected pods rule in result")
	}
	verbs := podsRule.Verbs
	sort.Strings(verbs)
	expected := []string{"get", "watch"}
	sort.Strings(expected)
	assertStringSliceEqual(t, verbs, expected)
}

// ============================================================================
// mergeVerbs() tests (helper function)
// ============================================================================

func TestMergeVerbs_Deduplication(t *testing.T) {
	result := mergeVerbs([]string{"get", "list"}, []string{"get", "watch"})
	sort.Strings(result)
	expected := []string{"get", "list", "watch"}
	sort.Strings(expected)
	assertStringSliceEqual(t, result, expected)
}

func TestMergeVerbs_WildcardInFirst(t *testing.T) {
	result := mergeVerbs([]string{"*"}, []string{"get", "list"})
	assertStringSliceEqual(t, result, []string{"*"})
}

func TestMergeVerbs_WildcardInSecond(t *testing.T) {
	result := mergeVerbs([]string{"get", "list"}, []string{"*"})
	assertStringSliceEqual(t, result, []string{"*"})
}

func TestMergeVerbs_EmptySlices(t *testing.T) {
	result := mergeVerbs([]string{}, []string{})
	if len(result) != 0 {
		t.Errorf("Expected empty result, got %v", result)
	}
}

func TestMergeVerbs_OneEmpty(t *testing.T) {
	result := mergeVerbs([]string{"get"}, []string{})
	assertStringSliceEqual(t, result, []string{"get"})
}

// ============================================================================
// Unit tests for getPermissionsForNamespace() - K8s to Proto conversion
// ============================================================================

// mockAuthorizationReviewer implements authorizationReviewer for testing
type mockAuthorizationReviewer struct {
	result *authorizationv1.SelfSubjectRulesReview
	err    error
}

func (m *mockAuthorizationReviewer) Create(
	ctx context.Context,
	review *authorizationv1.SelfSubjectRulesReview,
	opts metav1.CreateOptions,
) (*authorizationv1.SelfSubjectRulesReview, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.result, nil
}

func TestGetPermissionsForNamespace_OutputStructure(t *testing.T) {
	svc := newTestAuthService(t)

	// Mock returning K8s ResourceRules slice
	mock := &mockAuthorizationReviewer{
		result: &authorizationv1.SelfSubjectRulesReview{
			Status: authorizationv1.SubjectRulesReviewStatus{
				ResourceRules: []authorizationv1.ResourceRule{
					{
						Verbs:     []string{"get", "list"},
						APIGroups: []string{""},
						Resources: []string{"pods"},
					},
					{
						Verbs:     []string{"create"},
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

	// Assert: Returned PermissionSet is not nil
	if result == nil {
		t.Fatal("Expected non-nil PermissionSet")
	}

	// Assert: Each ResourceRule has Verbs, ApiGroups, Resources populated
	if len(result.ResourceRules) != 2 {
		t.Fatalf("Expected 2 rules, got %d", len(result.ResourceRules))
	}

	for i, rule := range result.ResourceRules {
		if len(rule.Verbs) == 0 {
			t.Errorf("Rule %d: expected non-empty Verbs", i)
		}
		if len(rule.ApiGroups) == 0 {
			t.Errorf("Rule %d: expected non-empty ApiGroups", i)
		}
		if len(rule.Resources) == 0 {
			t.Errorf("Rule %d: expected non-empty Resources", i)
		}
	}
}

func TestGetPermissionsForNamespace_EmptyRules(t *testing.T) {
	svc := newTestAuthService(t)

	// Mock returning empty ResourceRules slice
	mock := &mockAuthorizationReviewer{
		result: &authorizationv1.SelfSubjectRulesReview{
			Status: authorizationv1.SubjectRulesReviewStatus{
				ResourceRules: []authorizationv1.ResourceRule{},
			},
		},
	}

	result, err := svc.getPermissionsForNamespace(context.Background(), mock, "default")
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// Assert: Returns PermissionSet with empty ResourceRules (not nil)
	if result == nil {
		t.Fatal("Expected non-nil PermissionSet")
	}
	if result.ResourceRules == nil {
		t.Error("Expected non-nil ResourceRules slice")
	}
	if len(result.ResourceRules) != 0 {
		t.Errorf("Expected empty ResourceRules, got %d", len(result.ResourceRules))
	}
}

func TestGetPermissionsForNamespace_IncompleteFlag(t *testing.T) {
	svc := newTestAuthService(t)

	// Mock returning SelfSubjectRulesReviewStatus with Incomplete=true
	mock := &mockAuthorizationReviewer{
		result: &authorizationv1.SelfSubjectRulesReview{
			Status: authorizationv1.SubjectRulesReviewStatus{
				ResourceRules: []authorizationv1.ResourceRule{
					{Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"pods"}},
				},
				Incomplete: true,
			},
		},
	}

	result, err := svc.getPermissionsForNamespace(context.Background(), mock, "default")
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// Assert: PermissionSet.Incomplete = true
	if !result.Incomplete {
		t.Error("Expected Incomplete=true to be preserved")
	}
}

func TestGetPermissionsForNamespace_FieldMapping(t *testing.T) {
	svc := newTestAuthService(t)

	// Mock returning K8s ResourceRule with multi-apiGroup/resource.
	// After resolveWildcardVerbs() decomposition: 2 apiGroups × 2 resources = 4 rules.
	// ResourceNames are dropped during decomposition (by design).
	mock := &mockAuthorizationReviewer{
		result: &authorizationv1.SelfSubjectRulesReview{
			Status: authorizationv1.SubjectRulesReviewStatus{
				ResourceRules: []authorizationv1.ResourceRule{
					{
						Verbs:         []string{"get", "list", "watch"},
						APIGroups:     []string{"", "apps"},
						Resources:     []string{"pods", "deployments"},
						ResourceNames: []string{"specific-pod", "specific-deployment"},
					},
				},
			},
		},
	}

	result, err := svc.getPermissionsForNamespace(context.Background(), mock, "default")
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// After decomposition: 2 apiGroups × 2 resources = 4 rules
	if len(result.ResourceRules) != 4 {
		t.Fatalf("Expected 4 decomposed rules (2 apiGroups × 2 resources), got %d", len(result.ResourceRules))
	}

	// Each rule should have single apiGroup and single resource
	for i, rule := range result.ResourceRules {
		if len(rule.ApiGroups) != 1 {
			t.Errorf("Rule %d: expected 1 apiGroup, got %v", i, rule.ApiGroups)
		}
		if len(rule.Resources) != 1 {
			t.Errorf("Rule %d: expected 1 resource, got %v", i, rule.Resources)
		}
		// ResourceNames dropped during decomposition
		if len(rule.ResourceNames) != 0 {
			t.Errorf("Rule %d: expected ResourceNames dropped, got %v", i, rule.ResourceNames)
		}
		// Verbs preserved
		assertStringSliceEqual(t, rule.Verbs, []string{"get", "list", "watch"})
	}
}

func TestGetPermissionsForNamespace_NonResourceRulesIgnored(t *testing.T) {
	svc := newTestAuthService(t)

	// Mock returning SelfSubjectRulesReviewStatus with NonResourceRules
	mock := &mockAuthorizationReviewer{
		result: &authorizationv1.SelfSubjectRulesReview{
			Status: authorizationv1.SubjectRulesReviewStatus{
				ResourceRules: []authorizationv1.ResourceRule{
					{Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"pods"}},
				},
				NonResourceRules: []authorizationv1.NonResourceRule{
					{Verbs: []string{"get"}, NonResourceURLs: []string{"/healthz", "/version"}},
				},
			},
		},
	}

	result, err := svc.getPermissionsForNamespace(context.Background(), mock, "default")
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	// Assert: NonResourceRules are NOT in returned PermissionSet (intentionally skipped)
	// We should only have the resource rule, not the non-resource rule
	if len(result.ResourceRules) != 1 {
		t.Errorf("Expected 1 ResourceRule (NonResourceRules ignored), got %d", len(result.ResourceRules))
	}
}

func TestGetPermissionsForNamespace_Error(t *testing.T) {
	svc := newTestAuthService(t)

	// Mock returning error
	mock := &mockAuthorizationReviewer{
		err: fmt.Errorf("API server unavailable"),
	}

	result, err := svc.getPermissionsForNamespace(context.Background(), mock, "default")

	// Assert: error is returned
	if err == nil {
		t.Fatal("Expected error, got nil")
	}
	if result != nil {
		t.Error("Expected nil result on error")
	}
}

// ============================================================================
// Test Helpers
// ============================================================================

// newTestAuthService creates AuthService for unit testing with minimal dependencies
func newTestAuthService(t *testing.T) *AuthService {
	t.Helper()

	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR", // Suppress logs in tests
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	cfg := &config.AuthConfig{
		ConcurrencyLimit: 10,
	}

	// Note: clusterManager is nil for unit tests - we test internal functions only
	return &AuthService{
		logger: logger,
		config: cfg,
	}
}

// assertStringSliceEqual compares two string slices (order-insensitive comparison)
func assertStringSliceEqual(t *testing.T, got, want []string) {
	t.Helper()

	if len(got) != len(want) {
		t.Errorf("Slice length mismatch: got %v, want %v", got, want)
		return
	}

	// Sort copies for comparison
	gotSorted := make([]string, len(got))
	wantSorted := make([]string, len(want))
	copy(gotSorted, got)
	copy(wantSorted, want)
	sort.Strings(gotSorted)
	sort.Strings(wantSorted)

	for i := range gotSorted {
		if gotSorted[i] != wantSorted[i] {
			t.Errorf("Slice mismatch: got %v, want %v", got, want)
			return
		}
	}
}

package backend

// namespace_scope_test.go — the namespace scope DTO and the scope
// metadata a STATE_UPDATE carries to the frontend.

import (
	"reflect"
	"testing"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestConvertNamespaceScope(t *testing.T) {
	got := convertNamespaceScope(&scoutv1.NamespaceScope{
		Limited: true, ContextNamespace: "team-a", Truncated: true,
		Namespaces: []*scoutv1.NamespaceAccess{
			{Name: "team-a", State: scoutv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_ACCESSIBLE, FromContext: true},
			{Name: "team-b", State: scoutv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NO_ACCESS, Hinted: true},
			{Name: "gone", State: scoutv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_NOT_FOUND},
			{Name: "slow", State: scoutv1.NamespaceAccessState_NAMESPACE_ACCESS_STATE_UNSPECIFIED},
		},
	})
	want := NamespaceScope{
		Limited: true, ContextNamespace: "team-a", Truncated: true,
		Namespaces: []NamespaceAccess{
			{Name: "team-a", State: "ACCESSIBLE", FromContext: true},
			{Name: "team-b", State: "NO_ACCESS", Hinted: true},
			{Name: "gone", State: "NOT_FOUND"},
			{Name: "slow", State: "UNKNOWN"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("convertNamespaceScope = %+v, want %+v", got, want)
	}
	if empty := convertNamespaceScope(&scoutv1.NamespaceScope{}); empty.Namespaces == nil {
		t.Fatal("an empty scope must serialize namespaces as [], not null")
	}
}

func TestBuildSingleResourceEvent_ScopeMetadata(t *testing.T) {
	re := buildSingleResourceEvent("c1", "pods", &scoutv1.ResourceUpdate{
		EventType: scoutv1.ResourceUpdate_STATE_UPDATE,
		Metadata: &scoutv1.SubscriptionMetadata{
			Status:          scoutv1.SubscriptionStatus_SUBSCRIPTION_LIVE,
			Scope:           scoutv1.SubscriptionScope_SUBSCRIPTION_SCOPE_NAMESPACES,
			ScopeNamespaces: []string{"team-a", "team-b"},
			ScopeTruncated:  true,
		},
	})
	if re.SubscriptionScope != "NAMESPACES" || !reflect.DeepEqual(re.ScopeNamespaces, []string{"team-a", "team-b"}) || !re.ScopeTruncated {
		t.Fatalf("scope = %q %v %v, want NAMESPACES [team-a team-b] true", re.SubscriptionScope, re.ScopeNamespaces, re.ScopeTruncated)
	}
	if re.SubscriptionStatus != "SUBSCRIPTION_LIVE" {
		t.Fatalf("status = %q", re.SubscriptionStatus)
	}

	cluster := buildSingleResourceEvent("c1", "pods", &scoutv1.ResourceUpdate{
		EventType: scoutv1.ResourceUpdate_STATE_UPDATE,
		Metadata:  &scoutv1.SubscriptionMetadata{Scope: scoutv1.SubscriptionScope_SUBSCRIPTION_SCOPE_CLUSTER},
	})
	if cluster.SubscriptionScope != "CLUSTER" {
		t.Fatalf("scope = %q, want CLUSTER", cluster.SubscriptionScope)
	}
	namespaced := buildSingleResourceEvent("c1", "pods", &scoutv1.ResourceUpdate{
		EventType: scoutv1.ResourceUpdate_STATE_UPDATE, Metadata: &scoutv1.SubscriptionMetadata{},
	})
	if namespaced.SubscriptionScope != "" {
		t.Fatalf("a namespaced subscription reports scope %q, want none", namespaced.SubscriptionScope)
	}
}

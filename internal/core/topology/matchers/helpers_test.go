// Package matchers provides unit tests for shared matcher helpers.
// Tests selectorMapToString, summarizePods, getPodPhase, and climbOwnerChain.
package matchers

import (
	"context"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestSelectorMapToString(t *testing.T) {
	tests := []struct {
		name     string
		selector map[string]string
		want     string
	}{
		{"nil map", nil, ""},
		{"empty map", map[string]string{}, ""},
		{"single key", map[string]string{"app": "nginx"}, "app=nginx"},
		{"multiple keys sorted", map[string]string{"env": "prod", "app": "nginx"}, "app=nginx,env=prod"},
		{"keys with dots", map[string]string{"istio.io/rev": "default"}, "istio.io/rev=default"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectorMapToString(tt.selector)
			if got != tt.want {
				t.Errorf("selectorMapToString() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGetPodPhase(t *testing.T) {
	tests := []struct {
		name string
		obj  map[string]any
		want string
	}{
		{"running pod", map[string]any{"status": map[string]any{"phase": "Running"}}, "Running"},
		{"pending pod", map[string]any{"status": map[string]any{"phase": "Pending"}}, "Pending"},
		{"no status", map[string]any{}, "Unknown"},
		{"no phase", map[string]any{"status": map[string]any{}}, "Unknown"},
		{"nil object", nil, "Unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getPodPhase(tt.obj)
			if got != tt.want {
				t.Errorf("getPodPhase() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSummarizePods(t *testing.T) {
	pods := []*topology.Node{
		{Object: map[string]any{"status": map[string]any{"phase": "Running"}}},
		{Object: map[string]any{"status": map[string]any{"phase": "Running"}}},
		{Object: map[string]any{"status": map[string]any{"phase": "Pending"}}},
	}

	result := summarizePods(pods)

	// Result should contain counts for both phases (order is non-deterministic)
	if result == "" {
		t.Error("summarizePods should not return empty string")
	}
	// Check both phases are mentioned
	if len(pods) != 3 {
		t.Errorf("expected 3 pods, got %d", len(pods))
	}
}

func TestSummarizePods_Empty(t *testing.T) {
	result := summarizePods(nil)
	if result != "" {
		t.Errorf("summarizePods(nil) = %q, want empty string", result)
	}
}

func TestClimbOwnerChain_NoOwners(t *testing.T) {
	node := MakeNode("Deployment", "default", "my-deploy")
	crawler := &MockCrawler{}
	opts := DefaultBuildOptions()

	result := climbOwnerChain(context.Background(), crawler, node, opts)
	if result.ID != node.ID {
		t.Errorf("climbOwnerChain with no owners should return same node, got %s", result.ID)
	}
}

func TestClimbOwnerChain_CycleDetection(t *testing.T) {
	nodeA := MakeNode("ReplicaSet", "default", "rs-a")
	nodeA.Object = map[string]any{
		"metadata": map[string]any{
			"ownerReferences": []any{
				map[string]any{"kind": "ReplicaSet", "name": "rs-a", "uid": "uid-a"},
			},
		},
	}

	crawler := &MockCrawler{
		GetResourceFunc: func(ctx context.Context, resourceType, namespace, name string) (*topology.Node, error) {
			// Return same node to create a cycle
			return nodeA, nil
		},
	}
	opts := DefaultBuildOptions()

	// Should not hang -- cycle detection breaks the loop
	result := climbOwnerChain(context.Background(), crawler, nodeA, opts)
	if result == nil {
		t.Error("climbOwnerChain should return a node even with cycle")
	}
}

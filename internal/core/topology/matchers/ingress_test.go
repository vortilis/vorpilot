// Package matchers provides unit tests for IngressMatcher.
// Tests depth check behavior for IngressClass reverse lookup.
package matchers

import (
	"context"
	"testing"

	"vortilis.com/vorpilot/internal/core/topology"
)

func TestIngressMatcher_IngressClass_ReverseOnlyForRoot(t *testing.T) {
	tests := []struct {
		name         string
		currentDepth int
		wantReverse  bool
	}{
		{"depth=0 (root) should reverse lookup", 0, true},
		{"depth=1 should skip reverse lookup", 1, false},
		{"depth=2 should skip reverse lookup", 2, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matcher := NewIngressMatcher()
			listCalled := false

			crawler := &MockCrawler{
				ListResourcesFunc: func(ctx context.Context, resourceType, namespace, labelSelector string) ([]*topology.Node, error) {
					if resourceType == "ingresses" {
						listCalled = true
						if !tt.wantReverse {
							t.Error("ListResources called for ingresses when reverse should be skipped")
						}
					}
					return []*topology.Node{}, nil
				},
			}

			node := &topology.Node{
				ID:      "IngressClass//nginx",
				Kind:    "IngressClass",
				Name:    "nginx",
				Summary: make(map[string]string),
				Object:  map[string]any{},
			}

			opts := topology.BuildOptions{
				CurrentDepth:   tt.currentDepth,
				IncludeNetwork: true,
			}

			result, err := matcher.Match(context.Background(), node, crawler, opts)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tt.wantReverse {
				// At depth=0, reverse lookup should happen
				if !listCalled {
					t.Error("expected ListResources to be called at depth=0")
				}
			} else {
				// At depth>0, result should be empty (no reverse lookup)
				if len(result.Nodes) != 0 {
					t.Errorf("expected 0 nodes at depth>0, got %d", len(result.Nodes))
				}
				if len(result.Edges) != 0 {
					t.Errorf("expected 0 edges at depth>0, got %d", len(result.Edges))
				}
			}
		})
	}
}

package topology

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadsOutOfTimeAreAmongTheErrors(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	crawler := newReadOnce(&mockCrawler{})
	for range 50 {
		_, errors := crawler.ListResourcesMultiple(ctx, []ListRequest{{Key: "a", ResourceType: "a"}, {Key: "b", ResourceType: "b"}, {Key: "c", ResourceType: "c"}}, 1)
		require.Len(t, errors, 3)
		assert.Equal(t, ErrorTimeout, errors[0].Code)
		_, errors = crawler.GetResourcesBatch(ctx, []ResourceRef{{Name: "a"}, {Name: "b"}}, 1)
		require.Len(t, errors, 2)
	}

	graph := NewGraph("Service/ns/web")
	graph.AddNode(&Node{ID: "Service/ns/web", Kind: "Service", Name: "web", Namespace: "ns", Object: map[string]any{
		"spec": map[string]any{"selector": map[string]any{"app": "web"}}}})
	checkAccess(ctx, graph, crawler, BuildOptions{MaxConcurrent: 1, MaxNodes: 10})
	assert.Equal(t, []string{
		"network policies of namespace ns: the cluster did not answer in time", "pods of namespace ns: the cluster did not answer in time",
	}, graph.Policies.Failures)
}

// Each caller has a node of its own: the matchers write on it.
func TestReadOnce(t *testing.T) {
	var reads atomic.Int32
	crawler := newReadOnce(&mockCrawler{
		getResourceFunc: func(_ context.Context, resourceType, namespace, name string) (*Node, error) {
			reads.Add(1)
			if name == "gone" {
				return nil, fmt.Errorf("not found")
			}
			return makeTestNode(resourceType, namespace, name), nil
		},
		listResourcesFunc: func(context.Context, string, string, string) ([]*Node, error) {
			reads.Add(1)
			return []*Node{makeTestNode("Pod", "ns", "a")}, nil
		},
	})
	InParallel(20, 5, func(int) {
		node, err := crawler.GetResource(t.Context(), "things", "ns", "x")
		assert.NoError(t, err)
		node.Summary["own"] = "yes"
		_, err = crawler.GetResource(t.Context(), "things", "ns", "gone")
		assert.Error(t, err)
	})
	assert.EqualValues(t, 2, reads.Load())

	node, err := crawler.GetResource(t.Context(), "things", "ns", "x")
	require.NoError(t, err)
	assert.Empty(t, node.Summary)

	for range 2 {
		_, err = crawler.ListResources(t.Context(), "pods", "ns", "")
		require.NoError(t, err)
	}
	assert.EqualValues(t, 4, reads.Load(), "all pods of a namespace are not kept")
}

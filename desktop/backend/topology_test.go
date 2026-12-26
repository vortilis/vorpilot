package backend

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestConvertTopologyResponse(t *testing.T) {
	got, err := json.Marshal(convertTopologyResponse(&scoutv1.GetTopologyResponse{
		Graph: &scoutv1.TopologyGraph{
			RootId: "Service/ns/web", Truncated: true,
			Edges: []*scoutv1.TopologyEdge{{
				Id: "e", Relation: scoutv1.TopologyRelation_TOPOLOGY_RELATION_ALLOWED, Style: scoutv1.TopologyEdgeStyle_TOPOLOGY_EDGE_STYLE_DASHED,
				Access: &scoutv1.TopologyAccess{
					State: scoutv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_LIMITED, Varies: true, Policies: []string{"deny"},
					Ports: []*scoutv1.TopologyPortAccess{
						{Port: "80", State: scoutv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_LIMITED, AllowedFrom: []string{"any pod in the cluster"}},
						{Port: "81", State: scoutv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_CLOSED},
						{Port: "82", State: scoutv1.TopologyAccessState_TOPOLOGY_ACCESS_STATE_NO_PORT},
					},
				},
			}},
		},
		PolicyCheck: &scoutv1.TopologyPolicyCheck{Failures: []string{"x"}},
	}))
	require.NoError(t, err)
	assert.JSONEq(t, `{"errors": [], "policyCheck": {"failures": ["x"], "ignored": []}, "graph": {
		"rootId": "Service/ns/web", "nodes": [], "truncated": true, "edges": [{
			"id": "e", "source": "", "target": "", "relation": "ALLOWED", "style": "DASHED", "isBlocked": false,
			"access": {"state": "LIMITED", "varies": true, "policies": ["deny"], "ports": [
				{"port": "80", "state": "LIMITED", "allowedFrom": ["any pod in the cluster"]},
				{"port": "81", "state": "CLOSED", "allowedFrom": []}, {"port": "82", "state": "NO_PORT", "allowedFrom": []}]}}]}}`, string(got))

	unlimited := convertTopologyResponse(&scoutv1.GetTopologyResponse{Graph: &scoutv1.TopologyGraph{Edges: []*scoutv1.TopologyEdge{{Id: "e"}}}})
	assert.Nil(t, unlimited.Graph.Edges[0].Access)
	assert.Nil(t, unlimited.PolicyCheck)
}

// slowDiscovery answers when its caller gives up.
type slowDiscovery struct {
	scoutv1.DiscoveryServiceClient
	asked chan struct{}
}

func (c *slowDiscovery) GetTopology(ctx context.Context, _ *scoutv1.GetTopologyRequest, _ ...grpc.CallOption) (*scoutv1.GetTopologyResponse, error) {
	c.asked <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestCancelTopology(t *testing.T) {
	client := &slowDiscovery{asked: make(chan struct{}, 1)}
	b := &ScoutBackend{serverCtx: t.Context(), discoveryClient: client}
	done := make(chan error)
	go func() {
		_, err := b.GetTopology(TopologyRequest{RequestID: "a"})
		done <- err
	}()
	<-client.asked
	b.CancelTopology("a")
	assert.ErrorIs(t, <-done, context.Canceled)
}

// Every value of the contract has a name of its own here.
func TestTopologyNames(t *testing.T) {
	names := map[string]int{}
	for value := range scoutv1.TopologyRelation_name {
		names["relation "+relationToString(scoutv1.TopologyRelation(value))]++
	}
	for value := range scoutv1.TopologyNodeGroup_name {
		names["group "+nodeGroupToString(scoutv1.TopologyNodeGroup(value))]++
	}
	for name, times := range names {
		assert.Equal(t, 1, times, name)
	}
}

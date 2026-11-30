// cluster_helpers_projection_test.go pins the single direct-cluster projection
// — provider=DIRECT everywhere and field parity between the event form
// (mapClusterToProto / DirectClusterProto) and the List/Get form
// (DirectClusterInfo / ClusterInfoFromProto).
package kubernetes

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

// fullyPopulatedCluster sets every field that reaches the public projection.
func fullyPopulatedCluster() *Cluster {
	return &Cluster{
		ID:           "ctx-a",
		Name:         "cluster-a",
		Server:       "https://a.example",
		Status:       pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY,
		Context:      "ctx-a",
		Username:     "alice",
		Namespace:    "team-a",
		Version:      "v1.33.0",
		LastCheck:    time.Unix(1_700_000_000, 42),
		ErrorMessage: "boom",
		Reason:       pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_NEEDS_AUTH,
	}
}

func TestDirectClusterProto_ProviderDirectOnEveryPath(t *testing.T) {
	c := fullyPopulatedCluster()

	assert.Equal(t, pbv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT, mapClusterToProto(c).GetProvider(), "event path")
	assert.Equal(t, pbv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT, DirectClusterProto(c).GetProvider(), "snapshot path")
	assert.Equal(t, pbv1.ClusterProvider_CLUSTER_PROVIDER_DIRECT, DirectClusterInfo(c, false).GetProvider(), "List/Get path")
	assert.Equal(t, pbv1.ClusterPhase_CLUSTER_PHASE_UNSPECIFIED, DirectClusterInfo(c, false).GetPhase())
	assert.Equal(t, "ctx-a", DirectClusterInfo(c, false).GetId(), "id equals context for direct")

	assert.Nil(t, DirectClusterProto(nil))
	assert.Nil(t, DirectClusterInfo(nil, true))
	assert.Nil(t, ClusterInfoFromProto(nil, true))
}

// TestDirectClusterProjection_FieldParity walks both descriptors: every Cluster
// field has a same-named ClusterInfo field with the same value, ClusterInfo has
// exactly one extra field (is_active), and — for a fully populated input —
// every field except the remote-only phase and tunnel_replicas is set, so a new
// proto field that the helper forgets to copy fails here.
func TestDirectClusterProjection_FieldParity(t *testing.T) {
	c := fullyPopulatedCluster()
	event := mapClusterToProto(c)
	info := DirectClusterInfo(c, true)

	require.True(t, proto.Equal(event, DirectClusterProto(c)), "event and snapshot projections are identical")

	eventMsg := event.ProtoReflect()
	infoMsg := info.ProtoReflect()
	infoFields := infoMsg.Descriptor().Fields()
	eventFields := eventMsg.Descriptor().Fields()

	for i := 0; i < eventFields.Len(); i++ {
		fd := eventFields.Get(i)
		if fd.Name() != "phase" && fd.Name() != "tunnel_replicas" {
			assert.True(t, eventMsg.Has(fd), "Cluster.%s not populated by the direct projection", fd.Name())
		}
		infoFd := infoFields.ByName(fd.Name())
		if !assert.NotNil(t, infoFd, "ClusterInfo lacks Cluster.%s", fd.Name()) {
			continue
		}
		assertSameValue(t, fd, eventMsg.Get(fd), infoMsg.Get(infoFd))
	}

	var extra []protoreflect.Name
	for i := 0; i < infoFields.Len(); i++ {
		if eventFields.ByName(infoFields.Get(i).Name()) == nil {
			extra = append(extra, infoFields.Get(i).Name())
		}
	}
	assert.Equal(t, []protoreflect.Name{"is_active"}, extra)
	assert.True(t, info.GetIsActive())
}

func assertSameValue(t *testing.T, fd protoreflect.FieldDescriptor, a, b protoreflect.Value) {
	t.Helper()
	if fd.Kind() == protoreflect.MessageKind {
		assert.True(t, proto.Equal(a.Message().Interface(), b.Message().Interface()), "field %s differs", fd.Name())
		return
	}
	assert.Equal(t, a.Interface(), b.Interface(), "field %s differs", fd.Name())
}

func TestClusterInfoFromProto_CopiesLastCheck(t *testing.T) {
	event := DirectClusterProto(fullyPopulatedCluster())
	info := ClusterInfoFromProto(event, false)
	info.LastCheck.Seconds = 1
	assert.NotEqual(t, int64(1), event.GetLastCheck().GetSeconds(), "ClusterInfo must not alias the Cluster timestamp")
}

// The remote cluster's tunnel replica counts reach List/Get, copied like
// last_check; a record without them stays without.
func TestClusterInfoFromProto_CopiesTunnelReplicas(t *testing.T) {
	event := &pbv1.Cluster{Id: "remote-a", TunnelReplicas: &pbv1.TunnelReplicas{Expected: 3, Connected: 2}}
	info := ClusterInfoFromProto(event, false)
	require.True(t, proto.Equal(event.GetTunnelReplicas(), info.GetTunnelReplicas()))
	info.TunnelReplicas.Connected = 3
	assert.Equal(t, uint32(2), event.GetTunnelReplicas().GetConnected(), "ClusterInfo must not alias the counts")
	assert.Nil(t, ClusterInfoFromProto(&pbv1.Cluster{Id: "ctx"}, false).GetTunnelReplicas())
}

// cluster_debug_test.go — /debug/clusters says how and when the background
// passes last checked each cluster, so a status left standing is told from one
// that is checked: an unverified_reach pass does not move last_check.
package kubernetes

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestGetClustersDebugInfo_HowAClusterWasChecked(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"full":    {ID: "full", Context: "full", Server: "https://10.0.0.1:6443"},
		"dialed":  {ID: "dialed", Context: "dialed", Server: "https://10.0.0.2:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED},
		"proxied": {ID: "proxied", Context: "proxied", Server: "https://10.0.0.3:6443", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, hasProxy: true},
	})
	cm.managerConfig.ReachabilityProbeTimeout = time.Second
	cm.reachabilityDialFn = dialOK()
	cm.validateClusterFn = func(context.Context, string) error { return assert.AnError }

	infoOf := func() map[string]ClusterDebugInfo {
		out := make(map[string]ClusterDebugInfo)
		for _, info := range cm.GetClustersDebugInfo().Clusters {
			out[info.ID] = info
		}
		return out
	}
	before, err := json.Marshal(infoOf()["dialed"])
	require.NoError(t, err)
	assert.NotContains(t, string(before), "last_pass", "nothing is said before the first pass")
	assert.NotContains(t, string(before), "last_reach_check")

	cm.validateAllClusters(context.Background(), 2, pbv1.ValidationPassKind_VALIDATION_PASS_KIND_PERIODIC)
	info := infoOf()

	assert.Equal(t, "full", info["full"].LastPass)
	assert.False(t, info["full"].LastCheck.IsZero())
	assert.True(t, info["full"].LastReachCheck.IsZero())

	assert.Equal(t, "unverified_reach", info["dialed"].LastPass)
	assert.False(t, info["dialed"].LastPassAt.IsZero())
	assert.False(t, info["dialed"].LastReachCheck.IsZero())
	assert.NotEmpty(t, info["dialed"].LastReachCheckAgo)
	assert.True(t, info["dialed"].LastCheck.IsZero(), "a dial is no validation")

	assert.Equal(t, "unverified_reach", info["proxied"].LastPass)
	assert.True(t, info["proxied"].LastReachCheck.IsZero(), "a proxied host is not dialed")
}

// A reloaded kubeconfig keeps what is known of a cluster's checks, and so does a copy.
func TestClusterChecks_SurviveAReloadAndACopy(t *testing.T) {
	old := &Cluster{ID: "c", checks: clusterChecks{bucket: "reach", at: time.Unix(1, 0), dialed: time.Unix(2, 0)}}
	assert.Equal(t, old.checks, old.Clone().checks)
	reloaded := &Cluster{ID: "c"}
	preserveHealthData(reloaded, old)
	assert.Equal(t, old.checks, reloaded.checks)
}

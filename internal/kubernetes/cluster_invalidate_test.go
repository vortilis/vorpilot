// cluster_invalidate_test.go — invalidateClusterCaches closes a removed
// cluster's sessions and a changed one's with different closes, so a
// terminal's user is told whether the cluster is gone or only its connection
// changed.
package kubernetes

import (
	"testing"

	"github.com/stretchr/testify/assert"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestInvalidateClusterCaches_TellsRemovedFromChanged(t *testing.T) {
	const name = "direct"
	cm := newDirectTestManager(t, newLegacyDiscoveryServer(t, false), name)
	sessions := &mockSessionManager{}
	cm.sessionManager = sessions

	cm.invalidateClusterCaches(name, pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, "kubeconfig change", false)
	assert.Equal(t, []string{name}, sessions.changed)
	assert.Empty(t, sessions.removed)

	cm.invalidateClusterCaches(name, pbv1.ClusterUpdate_CHANGE_TYPE_CONFIGURATION, "cluster removed", true)
	assert.Equal(t, []string{name}, sessions.removed)
}

// cluster_health_reset_test.go covers resetValidatedStatuses: when the health
// validator's epoch ends (a replica lost the leadership, the manager stops) its
// verdicts go with it — every cluster is UNKNOWN by the time the epoch's done
// channel closes (so the next Start marks its own state after the reset, never
// before: its UNVERIFIED stays), a verdict of the ended epoch written late is
// dropped, and the next epoch validates again.
package kubernetes

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/config"
)

func clusterStatuses(cm *ClusterManager) map[string]pbv1.ClusterStatus {
	cm.clustersMutex.RLock()
	defer cm.clustersMutex.RUnlock()
	statuses := make(map[string]pbv1.ClusterStatus, len(cm.clusters))
	for id, cluster := range cm.clusters {
		statuses[id] = cluster.Status
	}
	return statuses
}

func TestHealthValidator_EpochEndResetsItsVerdicts(t *testing.T) {
	cm := createTestClusterManager(t, map[string]*Cluster{
		"good": mockCluster("good", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
		"bad":  mockCluster("bad", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	})
	cm.managerConfig.ValidationInterval = time.Hour
	cm.validateClusterFn = func(_ context.Context, id string) error {
		if id == "bad" {
			return errors.New("connection refused")
		}
		return nil
	}
	verdicts := map[string]pbv1.ClusterStatus{
		"good": pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY,
		"bad":  pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY,
	}

	epoch, end := context.WithCancel(context.Background())
	require.NoError(t, cm.Start(epoch))
	require.Eventually(t, func() bool {
		statuses := clusterStatuses(cm)
		return statuses["good"] == verdicts["good"] && statuses["bad"] == verdicts["bad"]
	}, 5*time.Second, 5*time.Millisecond)
	cm.clustersMutex.Lock()
	cm.clusters["bad"].unreachableOverlay = true
	done := cm.healthValidatorDone
	cm.clustersMutex.Unlock()
	endedGen := cm.validationGen.Load()

	end()
	<-done
	for id, status := range clusterStatuses(cm) {
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, status,
			"%s is reset before the epoch's done channel closes", id)
	}
	cm.clustersMutex.RLock()
	assert.Empty(t, cm.clusters["bad"].ErrorMessage)
	assert.Equal(t, pbv1.ClusterStatusReason_CLUSTER_STATUS_REASON_UNSPECIFIED, cm.clusters["bad"].Reason)
	assert.False(t, cm.clusters["bad"].unreachableOverlay)
	cm.clustersMutex.RUnlock()

	cm.processValidationResultGen("bad", errors.New("late verdict"), false, endedGen)
	assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, clusterStatuses(cm)["bad"],
		"a verdict of the ended epoch is dropped")

	require.NoError(t, cm.Start(context.Background()))
	t.Cleanup(func() { _ = cm.Stop() })
	require.Eventually(t, func() bool {
		statuses := clusterStatuses(cm)
		return statuses["good"] == verdicts["good"] && statuses["bad"] == verdicts["bad"]
	}, 5*time.Second, 5*time.Millisecond, "the next epoch validates again")
}

// The next epoch marks its exec-auth clusters UNVERIFIED only once the previous
// epoch's reset is done (Start waits for its done channel), so the reset never
// turns the new epoch's UNVERIFIED back into UNKNOWN.
func TestHealthValidator_NextEpochKeepsItsUnverified(t *testing.T) {
	t.Setenv("SCOUT_DEFER_EXEC_AUTH_PROBE", "true")
	cm := createTestClusterManager(t, map[string]*Cluster{
		"exec": mockCluster("exec", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN),
	})
	cm.config = buildKubeconfigWithExec("exec", "user")
	cm.appConfig = &config.Config{}
	cm.managerConfig.ValidationInterval = time.Hour
	cm.reachabilityDialFn = func(string, string, time.Duration) (net.Conn, error) {
		return nil, errors.New("unreachable")
	}
	unverified := func() bool {
		return clusterStatuses(cm)["exec"] == pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED
	}

	epoch, end := context.WithCancel(context.Background())
	require.NoError(t, cm.Start(epoch))
	require.Eventually(t, unverified, 5*time.Second, 5*time.Millisecond)

	end()
	require.NoError(t, cm.Start(context.Background()))
	t.Cleanup(func() { _ = cm.Stop() })
	require.Eventually(t, unverified, 5*time.Second, 5*time.Millisecond, "the new epoch marks its own UNVERIFIED")
	require.Never(t, func() bool { return !unverified() }, 200*time.Millisecond, 5*time.Millisecond,
		"no late reset of the ended epoch takes it back")
}

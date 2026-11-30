// Package kubernetes - cluster_helpers_test.go
//
// Unit tests for the connectivity-overlay data layer: Cluster.Clone()
// preservation of unreachableOverlay (the Clone-drop guard),
// effectiveStatus projection truth table, and the decision that
// preserveHealthData drops the overlay across RefreshConfig. Also covers the
// service-layer read-site projection contract: an overlaid
// UNVERIFIED cluster reads UNHEALTHY through the exact Clone()→EffectiveStatus
// transform the gRPC service read paths apply.
package kubernetes

import (
	"testing"

	"github.com/stretchr/testify/assert"
	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestClonePreservesUnreachableOverlay(t *testing.T) {
	t.Run("overlay true round-trips", func(t *testing.T) {
		c := &Cluster{ID: "c1", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, unreachableOverlay: true}
		got := c.Clone()
		assert.True(t, got.unreachableOverlay, "Clone must preserve unreachableOverlay=true")
	})
	t.Run("overlay false default round-trips", func(t *testing.T) {
		c := &Cluster{ID: "c1", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED}
		got := c.Clone()
		assert.False(t, got.unreachableOverlay, "zero-value overlay must stay false (no accidental flip)")
	})
}

func TestEffectiveStatus(t *testing.T) {
	cases := []struct {
		name    string
		status  pbv1.ClusterStatus
		overlay bool
		want    pbv1.ClusterStatus
	}{
		{"UNVERIFIED+overlay → UNHEALTHY", pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, true, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY},
		{"UNVERIFIED+no-overlay → UNVERIFIED", pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, false, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED},
		// HEALTHY is overlay-eligible (interactive cluster with an
		// unreachable controlplane projects visible RED-connectivity), so
		// HEALTHY+overlay → UNHEALTHY.
		{"HEALTHY+overlay → UNHEALTHY", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, true, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY},
		{"HEALTHY+no-overlay → HEALTHY", pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY, false, pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY},
		{"UNHEALTHY+overlay → UNHEALTHY (passthrough, not eligible)", pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, true, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY},
		{"UNKNOWN+overlay → UNKNOWN (passthrough)", pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, true, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Cluster{Status: tc.status, unreachableOverlay: tc.overlay}
			assert.Equal(t, tc.want, effectiveStatus(c))
		})
	}
}

func TestPreserveHealthDataDropsOverlay(t *testing.T) {
	oldC := &Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, unreachableOverlay: true}
	newC := &Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, unreachableOverlay: false}
	preserveHealthData(newC, oldC)
	assert.False(t, newC.unreachableOverlay, "preserveHealthData must NOT copy the overlay (transient drop-and-re-derive)")
}

// TestEffectiveStatus_ExportedWrapper pins the exported EffectiveStatus wrapper
// — nil-safe → ClusterStatus zero value (UNKNOWN), and
// delegation to the internal effectiveStatus rule.
func TestEffectiveStatus_ExportedWrapper(t *testing.T) {
	t.Run("nil cluster → UNKNOWN zero value (nil-safe)", func(t *testing.T) {
		// ClusterStatus has NO _UNSPECIFIED member; its zero value is _UNKNOWN (=0).
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNKNOWN, EffectiveStatus(nil))
	})
	t.Run("exported wrapper agrees with internal", func(t *testing.T) {
		c := &Cluster{Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, unreachableOverlay: true}
		assert.Equal(t, effectiveStatus(c), EffectiveStatus(c), "wrapper must delegate to the internal rule")
	})
}

// TestServiceReadPathProjection mirrors the service-layer read sites:
// the service holds a Clone()d copy and projects it through
// EffectiveStatus. An overlaid UNVERIFIED cluster MUST read UNHEALTHY
// (split-brain regression). Cleared overlay restores visible UNVERIFIED.
func TestServiceReadPathProjection(t *testing.T) {
	t.Run("overlaid UNVERIFIED reads UNHEALTHY through Clone then EffectiveStatus", func(t *testing.T) {
		src := &Cluster{ID: "c1", Context: "ctx-c1", Server: "https://10.0.0.1:6443",
			Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, unreachableOverlay: true}
		clone := src.Clone() // what ListClusters()/GetClusterByName() hand the service
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNHEALTHY, EffectiveStatus(clone),
			"service read path must report UNHEALTHY for an unreachable-overlay UNVERIFIED cluster")
	})
	t.Run("non-overlaid UNVERIFIED still reads UNVERIFIED through the read path", func(t *testing.T) {
		src := &Cluster{ID: "c1", Status: pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED}
		assert.Equal(t, pbv1.ClusterStatus_CLUSTER_STATUS_UNVERIFIED, EffectiveStatus(src.Clone()),
			"no overlay → read path shows the true UNVERIFIED (no false RED)")
	})
}

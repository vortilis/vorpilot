// apis_test.go pins the lifecycle table to what it must know: APIDataMinor is
// the k8s.io/api of go.mod, the removals the floor promises are present (a
// bump that drops one fails here, and apiTableFloor moves up), replacements
// read through.
package upgrade

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestAPIDataMinorMatchesGoMod(t *testing.T) {
	data, err := os.ReadFile("../../../go.mod")
	require.NoError(t, err)
	match := regexp.MustCompile(`(?m)^\s*k8s\.io/api v0\.(\d+)\.`).FindSubmatch(data)
	require.NotNil(t, match, "k8s.io/api not in go.mod")
	require.Equal(t, "1."+string(match[1]), APIDataMinor.String(),
		"k8s.io/api moved: update APIDataMinor (and check apiTableFloor)")
}

func TestLifecycleTableKnowsTheRemovalsFromTheFloorOn(t *testing.T) {
	table := lifecycle()
	known := []struct {
		group, version, kind string
		removed              string
		replacement          string
	}{
		{"storage.k8s.io", "v1beta1", "CSIStorageCapacity", "1.27", "storage.k8s.io/v1, Kind=CSIStorageCapacity"},
		{"flowcontrol.apiserver.k8s.io", "v1beta2", "FlowSchema", "1.29", "flowcontrol.apiserver.k8s.io/v1beta3, Kind=FlowSchema"},
		{"flowcontrol.apiserver.k8s.io", "v1beta3", "FlowSchema", "1.32", "flowcontrol.apiserver.k8s.io/v1, Kind=FlowSchema"},
		{"flowcontrol.apiserver.k8s.io", "v1beta3", "PriorityLevelConfiguration", "1.32", "flowcontrol.apiserver.k8s.io/v1, Kind=PriorityLevelConfiguration"},
		{"admissionregistration.k8s.io", "v1beta1", "ValidatingAdmissionPolicy", "1.34", ""},
		{"networking.k8s.io", "v1beta1", "ServiceCIDR", "1.37", ""},
	}
	for _, k := range known {
		gvk := schema.GroupVersionKind{Group: k.group, Version: k.version, Kind: k.kind}
		entry, ok := table.lookup(gvk)
		require.True(t, ok, "%s left k8s.io/api: raise apiTableFloor", gvk)
		require.Equal(t, minor(k.removed), entry.Removed, gvk.String())
		if k.replacement == "" {
			require.True(t, entry.Replacement.Empty(), gvk.String())
		} else {
			require.Equal(t, k.replacement, entry.Replacement.String(), gvk.String())
		}
	}
	require.False(t, apiTableFloor.Less(minor("1.27")), "the floor is below what the table holds")
}

func TestLifecycleTableLeavesOutKindsWithoutRemoval(t *testing.T) {
	_, ok := lifecycle().lookup(schema.GroupVersionKind{Version: "v1", Kind: "Endpoints"})
	require.False(t, ok, "v1 Endpoints is deprecated without a removal")
	versions := lifecycle().versions
	for i := 1; i < len(versions); i++ {
		require.False(t, versions[i].Removed.Less(versions[i-1].Removed), "ordered by removal")
	}
}

func TestTargetGroupKind(t *testing.T) {
	entry, _ := lifecycle().lookup(fsV1beta3)
	require.Equal(t, fsV1.GroupKind(), entry.TargetGroupKind())
	vap, _ := lifecycle().lookup(schema.GroupVersionKind{Group: "admissionregistration.k8s.io", Version: "v1beta1", Kind: "ValidatingAdmissionPolicy"})
	require.Equal(t, schema.GroupKind{Group: "admissionregistration.k8s.io", Kind: "ValidatingAdmissionPolicy"}, vap.TargetGroupKind())
}

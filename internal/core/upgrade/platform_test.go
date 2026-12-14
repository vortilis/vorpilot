// platform_test.go: pools from node labels, the platform from the version
// suffix or the nodes, and each platform's node window.
package upgrade

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPoolOf(t *testing.T) {
	cases := []struct {
		labels map[string]string
		pool   string
		kind   PoolKind
	}{
		{map[string]string{labelEKSComputeType: "fargate"}, "Fargate", PoolFargate},
		{map[string]string{labelEKSComputeType: "auto", labelKarpenterPool: "general-purpose"}, "general-purpose", PoolAutoMode},
		{map[string]string{labelEKSNodegroup: "ng-1"}, "ng-1", PoolManaged},
		{map[string]string{labelGKENodePool: "default-pool"}, "default-pool", PoolManaged},
		{map[string]string{labelAKSPoolLegacy: "nodepool1"}, "nodepool1", PoolManaged},
		{map[string]string{labelKarpenterPool: "default"}, "default", PoolKarpenter},
		{map[string]string{}, "", PoolSelfManaged},
	}
	for _, c := range cases {
		pool, kind := PoolOf(c.labels)
		require.Equal(t, c.pool, pool, c.labels)
		require.Equal(t, c.kind, kind, c.labels)
	}
}

func TestDetectPlatform(t *testing.T) {
	version := func(git string) ServerVersion {
		v, err := ParseServerVersion(git)
		require.NoError(t, err)
		return v
	}
	require.Equal(t, PlatformEKS, DetectPlatform(version("v1.31.4-eks-a737599"), nil, nil))
	require.Equal(t, PlatformGKE, DetectPlatform(version("v1.30.5-gke.1014001"), nil, nil))
	require.Equal(t, PlatformK3s, DetectPlatform(version("v1.31.4+k3s1"), nil, nil))
	require.Equal(t, PlatformRKE2, DetectPlatform(version("v1.31.4+rke2r1"), nil, nil))
	require.Equal(t, PlatformOpenShift, DetectPlatform(version("v1.31.4"), nil, map[string]bool{openShiftGroup: true}))
	aks := []NodeFacts{{ProviderID: "azure:///subscriptions/x", PoolKind: PoolManaged}}
	require.Equal(t, PlatformAKS, DetectPlatform(version("v1.31.4"), aks, nil))
	selfManagedOnAzure := []NodeFacts{{ProviderID: "azure:///subscriptions/x", PoolKind: PoolSelfManaged}}
	require.Equal(t, PlatformKubernetes, DetectPlatform(version("v1.31.4"), selfManagedOnAzure, nil))
	karpenterOnAWS := []NodeFacts{{ProviderID: "aws:///eu-west-1a/i-1", PoolKind: PoolKarpenter}}
	require.Equal(t, PlatformKubernetes, DetectPlatform(version("v1.31.4"), karpenterOnAWS, nil), "kops or kubeadm on AWS is not EKS")
}

func TestNodeWindow(t *testing.T) {
	require.Equal(t, 3, RulesFor(PlatformKubernetes).NodeWindow(minor("1.28")))
	require.Equal(t, 2, RulesFor(PlatformKubernetes).NodeWindow(minor("1.27")))
	require.Equal(t, 2, RulesFor(PlatformGKE).NodeWindow(minor("1.33")))
	require.Equal(t, 3, RulesFor(PlatformEKS).NodeWindow(minor("1.33")))
	require.Equal(t, 3, RulesFor(PlatformAKS).NodeWindow(minor("1.33")))
}

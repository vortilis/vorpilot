// version_test.go: GitVersions of the platforms parse, keep their suffix for
// shaped targets, paths step one minor, tags and image references yield minors.
package upgrade

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseServerVersion(t *testing.T) {
	cases := map[string]ServerVersion{
		"v1.31.4-eks-a737599": {Minor: minor("1.31"), Patch: 4, Suffix: "-eks-a737599"},
		"v1.30.5-gke.1014001": {Minor: minor("1.30"), Patch: 5, Suffix: "-gke.1014001"},
		"v1.31.4+k3s1":        {Minor: minor("1.31"), Patch: 4, Suffix: "+k3s1"},
		"v1.32.0":             {Minor: minor("1.32"), Patch: 0, Suffix: ""},
	}
	for git, want := range cases {
		got, err := ParseServerVersion(git)
		require.NoError(t, err, git)
		want.Git = git
		require.Equal(t, want, got, git)
	}
	_, err := ParseServerVersion("devel")
	require.Error(t, err)
}

func TestShapedKeepsTheSuffix(t *testing.T) {
	v, err := ParseServerVersion("v1.31.4-eks-a737599")
	require.NoError(t, err)
	require.Equal(t, "v1.33.0-eks-a737599", v.Shaped(minor("1.33"), 0))
	require.Equal(t, "v1.33.99-eks-a737599", v.Shaped(minor("1.33"), highPatch))
}

func TestPath(t *testing.T) {
	require.Equal(t, []Step{{From: minor("1.31"), To: minor("1.32")}, {From: minor("1.32"), To: minor("1.33")}},
		Path(minor("1.31"), minor("1.33")))
	require.Empty(t, Path(minor("1.33"), minor("1.33")))
	require.Empty(t, Path(minor("1.34"), minor("1.33")))
}

func TestMinorOfTagAndImageTag(t *testing.T) {
	for tag, want := range map[string]string{
		"v1.31.2": "1.31", "v1.31.2-eksbuild.3": "1.31", "v1.30.5-gke.1014001": "1.30", "1.29": "1.29",
	} {
		got, ok := MinorOfTag(tag)
		require.True(t, ok, tag)
		require.Equal(t, minor(want), got, tag)
	}
	for _, tag := range []string{"", "latest", "2.1.0"} {
		_, ok := MinorOfTag(tag)
		require.False(t, ok, tag)
	}
	require.Equal(t, "v1.31.2-eksbuild.3", imageTag("602401143452.dkr.ecr.eu-west-1.amazonaws.com/eks/kube-proxy:v1.31.2-eksbuild.3"))
	require.Equal(t, "v1.30.1", imageTag("registry.k8s.io/kube-proxy:v1.30.1@sha256:abc"))
	require.Equal(t, "", imageTag("localhost:5000/kube-proxy"))
	require.Equal(t, "", imageTag("registry.k8s.io/kube-proxy@sha256:abc"))
}

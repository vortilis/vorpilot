// collect_nodes_test.go: a node keeps the OS SKU its AKS pool asked for;
// kube-proxy's mode is read from --proxy-mode, or from the ConfigMap file
// --config names (mounted whole, by subPath or through items); a refused
// ConfigMap is no access, a missing flag no data.
package upgrade

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func configMapVolume(name string, items ...corev1.KeyToPath) corev1.Volume {
	return corev1.Volume{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
		LocalObjectReference: corev1.LocalObjectReference{Name: name}, Items: items,
	}}}
}

func TestCollectNodes_AKSOSSKU(t *testing.T) {
	core := kubefake.NewClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "a", Labels: map[string]string{
			labelAKSPool: "jammy", labelAKSOSSKU: "Ubuntu2204", "kubernetes.azure.com/os-sku": "Ubuntu", labelAKSFIPS: "true",
		}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "b", Labels: map[string]string{labelAKSPool: "old", "kubernetes.azure.com/os-sku": "Ubuntu"}}},
	)
	nodes, coverage := collectNodes(context.Background(), core, Options{}.withDefaults())
	require.Equal(t, CoverageChecked, coverage.State)
	require.Equal(t, "Ubuntu2204", nodes[0].OSSKU, "the SKU asked for")
	require.Empty(t, nodes[1].OSSKU, "the plain os-sku label is not read")
	require.True(t, nodes[0].FIPS)
	require.False(t, nodes[1].FIPS)
}

func TestProxyMode(t *testing.T) {
	core := kubefake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "kube-proxy", Namespace: kubeSystem},
		Data: map[string]string{
			"config.conf": "apiVersion: kubeproxy.config.k8s.io/v1alpha1\nkind: KubeProxyConfiguration\nmode: ipvs\n",
			"empty.conf":  "kind: KubeProxyConfiguration\n",
		},
	})
	ctx := context.Background()
	cases := []struct {
		name      string
		spec      corev1.PodSpec
		container corev1.Container
		mode      string
		state     CoverageState
	}{
		{name: "flag", container: corev1.Container{Args: []string{"--proxy-mode=IPVS"}}, mode: "ipvs", state: CoverageChecked},
		{name: "flag in a shell line", container: corev1.Container{Command: []string{"/bin/sh", "-c", "exec kube-proxy --proxy-mode nftables --v=2"}}, mode: "nftables", state: CoverageChecked},
		{
			name:      "kubeadm",
			spec:      corev1.PodSpec{Volumes: []corev1.Volume{configMapVolume("kube-proxy")}},
			container: corev1.Container{Command: []string{"/usr/local/bin/kube-proxy", "--config=/var/lib/kube-proxy/config.conf"}, VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/var/lib/kube-proxy"}}},
			mode:      "ipvs", state: CoverageChecked,
		},
		{
			name:      "subPath, default mode",
			spec:      corev1.PodSpec{Volumes: []corev1.Volume{configMapVolume("kube-proxy")}},
			container: corev1.Container{Args: []string{"--config", "/etc/kp.yaml"}, VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/etc/kp.yaml", SubPath: "empty.conf"}}},
			mode:      "iptables", state: CoverageChecked,
		},
		{
			name:      "items",
			spec:      corev1.PodSpec{Volumes: []corev1.Volume{configMapVolume("kube-proxy", corev1.KeyToPath{Key: "config.conf", Path: "kp.yaml"})}},
			container: corev1.Container{Args: []string{"--config=/etc/kube-proxy/kp.yaml"}, VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/etc/kube-proxy/"}}},
			mode:      "ipvs", state: CoverageChecked,
		},
		{name: "no flag", container: corev1.Container{Args: []string{"--v=2"}}, state: CoverageNoData},
		{name: "a host file", container: corev1.Container{Args: []string{"--config=/etc/kp.yaml"}}, state: CoverageNoData},
		{
			name: "--config wins over --proxy-mode",
			spec: corev1.PodSpec{Volumes: []corev1.Volume{configMapVolume("kube-proxy")}},
			container: corev1.Container{
				Args:         []string{"--proxy-mode=iptables", "--config=/var/lib/kube-proxy/config.conf"},
				VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/var/lib/kube-proxy"}},
			},
			mode: "ipvs", state: CoverageChecked,
		},
		{
			name:      "a missing key",
			spec:      corev1.PodSpec{Volumes: []corev1.Volume{configMapVolume("kube-proxy")}},
			container: corev1.Container{Args: []string{"--config=/var/lib/kube-proxy/other.conf"}, VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/var/lib/kube-proxy"}}},
			state:     CoverageNoData,
		},
		{name: "from an environment variable", container: corev1.Container{Args: []string{"--proxy-mode=$(PROXY_MODE)"}}, state: CoverageNoData},
	}
	for _, c := range cases {
		mode, coverage := proxyMode(ctx, core, &c.spec, &c.container)
		require.Equal(t, c.mode, mode, c.name)
		require.Equal(t, c.state, coverage.State, "%s: %s", c.name, coverage.Note)
	}

	core.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "kube-proxy", errors.New("no"))
	})
	_, coverage := proxyMode(ctx, core, &cases[2].spec, &cases[2].container)
	require.Equal(t, CoverageNoAccess, coverage.State)
	require.Contains(t, coverage.Note, "ConfigMap kube-system/kube-proxy")
}

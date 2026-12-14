// collect_nodes.go: the nodes (kubelet versions, pools, provider IDs and the
// nodeInfo the node rules read) and the kube-proxy DaemonSet's version and
// proxy mode.
package upgrade

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"
)

// collectNodes reads every node, a page at a time, keeping NodeFacts only.
func collectNodes(ctx context.Context, core kubernetes.Interface, opts Options) ([]NodeFacts, Coverage) {
	var nodes []NodeFacts
	list := metav1.ListOptions{Limit: opts.PageSize}
	for {
		page, err := core.CoreV1().Nodes().List(ctx, list)
		if err != nil {
			return nodes, partialOf(err, "list nodes", len(nodes), len(nodes))
		}
		for i := range page.Items {
			node := &page.Items[i]
			info := node.Status.NodeInfo
			pool, kind := PoolOf(node.Labels)
			facts := NodeFacts{
				Name: node.Name, Kubelet: info.KubeletVersion, ProviderID: node.Spec.ProviderID,
				Pool: pool, PoolKind: kind, Zone: node.Labels[labelZone],
				OSImage: info.OSImage, KernelVersion: info.KernelVersion, Runtime: info.ContainerRuntimeVersion,
				OS: info.OperatingSystem, Arch: info.Architecture, Ready: nodeReady(node.Status.Conditions),
				OSSKU: node.Labels[labelAKSOSSKU], FIPS: node.Labels[labelAKSFIPS] == "true",
			}
			facts.KubeletMinor, _ = MinorOfTag(info.KubeletVersion)
			nodes = append(nodes, facts)
		}
		if page.Continue == "" {
			return nodes, Coverage{State: CoverageChecked, Scanned: len(nodes), Total: len(nodes)}
		}
		if len(nodes) >= opts.ObjectLimit {
			return nodes, Coverage{State: CoveragePartial, Note: "Too many nodes to read them all.",
				Scanned: len(nodes), Total: len(nodes) + remaining(page.RemainingItemCount)}
		}
		list.Continue = page.Continue
	}
}

// nodeReady: the node's Ready condition is True.
func nodeReady(conditions []corev1.NodeCondition) bool {
	for _, condition := range conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// remaining reads a list's remainingItemCount (0 when the server gives none).
func remaining(count *int64) int {
	if count == nil {
		return 0
	}
	return int(*count)
}

// collectKubeProxy reads the kube-proxy DaemonSet in kube-system: its version
// from the image tag, and its proxy mode. Platforms that run kube-proxy
// otherwise (as static pods, built into the node's own binary) or replace it
// have none. The two coverages are the version's and the mode's.
func collectKubeProxy(ctx context.Context, core kubernetes.Interface) (KubeProxyFacts, Coverage, Coverage) {
	daemonSet, err := core.AppsV1().DaemonSets(kubeSystem).Get(ctx, kubeProxyName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		none := Coverage{State: CoverageNotApplicable, Note: "No kube-proxy DaemonSet in kube-system."}
		return KubeProxyFacts{}, none, none
	}
	if err != nil {
		coverage := coverageOf(err, "read the kube-proxy DaemonSet")
		return KubeProxyFacts{}, coverage, coverage
	}
	spec := &daemonSet.Spec.Template.Spec
	container := proxyContainer(spec.Containers)
	facts := KubeProxyFacts{Found: true}
	var modeCoverage Coverage
	if container != nil {
		facts.Image = container.Image
		facts.Mode, modeCoverage = proxyMode(ctx, core, spec, container)
	} else {
		modeCoverage = Coverage{State: CoverageNoData, Note: "The kube-proxy DaemonSet has no container."}
	}
	var ok bool
	if facts.Minor, ok = MinorOfTag(imageTag(facts.Image)); !ok {
		return facts, Coverage{State: CoverageNoData, Note: "The kube-proxy image tag names no version."}, modeCoverage
	}
	return facts, Coverage{State: CoverageChecked}, modeCoverage
}

// proxyContainer is the container named kube-proxy, else the first; nil
// without containers.
func proxyContainer(containers []corev1.Container) *corev1.Container {
	for i := range containers {
		if containers[i].Name == kubeProxyName {
			return &containers[i]
		}
	}
	if len(containers) > 0 {
		return &containers[0]
	}
	return nil
}

// kubeProxyConfigMode is the one field of KubeProxyConfiguration the check
// reads.
type kubeProxyConfigMode struct {
	Mode string `json:"mode"`
}

// proxyMode reads the mode kube-proxy runs in: from the configuration file
// --config names, in the ConfigMap mounted there (how kubeadm and EKS deploy
// it), else from --proxy-mode, which kube-proxy ignores when --config is set.
// An empty mode is the default, iptables on Linux.
func proxyMode(ctx context.Context, core kubernetes.Interface, spec *corev1.PodSpec, container *corev1.Container) (string, Coverage) {
	args := commandArgs(container)
	path, ok := flagValue(args, "--config")
	if !ok {
		mode, ok := flagValue(args, "--proxy-mode")
		if !ok {
			return "", Coverage{State: CoverageNoData, Note: "The kube-proxy DaemonSet sets neither --config nor --proxy-mode."}
		}
		return checkedMode(mode)
	}
	name, key, ok := configMapOfFile(spec, container, path)
	if !ok {
		return "", Coverage{State: CoverageNoData, Note: "kube-proxy reads its configuration from a file that is not in a ConfigMap."}
	}
	configMap, err := core.CoreV1().ConfigMaps(kubeSystem).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", coverageOf(err, "read kube-proxy's configuration (ConfigMap "+kubeSystem+"/"+name+")")
	}
	data, ok := configMap.Data[key]
	if !ok {
		return "", Coverage{State: CoverageNoData, Note: fmt.Sprintf("The ConfigMap %s/%s has no key %s for kube-proxy's configuration.", kubeSystem, name, key)}
	}
	var config kubeProxyConfigMode
	if err := yaml.Unmarshal([]byte(data), &config); err != nil {
		return "", Coverage{State: CoverageNoData, Note: "kube-proxy's configuration does not parse: " + shortError(err)}
	}
	return checkedMode(config.Mode)
}

// checkedMode is a mode as read: the default for an empty one; unknown when
// it comes from an environment variable ("$(PROXY_MODE)").
func checkedMode(mode string) (string, Coverage) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch {
	case strings.Contains(mode, "$("):
		return "", Coverage{State: CoverageNoData, Note: "kube-proxy's mode is set from an environment variable."}
	case mode == "":
		mode = "iptables"
	}
	return mode, Coverage{State: CoverageChecked}
}

// commandArgs splits a container's command and arguments into words, so a
// flag inside a shell line ("sh -c 'kube-proxy --config=…'") is found too.
func commandArgs(container *corev1.Container) []string {
	var words []string
	for _, part := range append(append([]string{}, container.Command...), container.Args...) {
		for _, word := range strings.Fields(part) {
			words = append(words, strings.Trim(word, `'"`))
		}
	}
	return words
}

// flagValue reads --name=value or --name value from args.
func flagValue(args []string, name string) (string, bool) {
	for i, arg := range args {
		if value, ok := strings.CutPrefix(arg, name+"="); ok {
			return value, true
		}
		if arg == name && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

// configMapOfFile finds the ConfigMap and key a container reads path from.
func configMapOfFile(spec *corev1.PodSpec, container *corev1.Container, path string) (string, string, bool) {
	for _, mount := range container.VolumeMounts {
		var file string
		switch {
		case mount.SubPath != "" && path == mount.MountPath:
			file = mount.SubPath
		case strings.HasPrefix(path, strings.TrimSuffix(mount.MountPath, "/")+"/"):
			file = strings.TrimPrefix(path, strings.TrimSuffix(mount.MountPath, "/")+"/")
		default:
			continue
		}
		for _, volume := range spec.Volumes {
			if volume.Name != mount.Name || volume.ConfigMap == nil {
				continue
			}
			key := file
			for _, item := range volume.ConfigMap.Items {
				if item.Path == file {
					key = item.Key
				}
			}
			return volume.ConfigMap.Name, key, true
		}
	}
	return "", "", false
}

// imageTag is the tag of an image reference ("" without one).
func imageTag(image string) string {
	if at := strings.Index(image, "@"); at >= 0 {
		image = image[:at]
	}
	slash := strings.LastIndex(image, "/")
	colon := strings.LastIndex(image, ":")
	if colon <= slash {
		return ""
	}
	return image[colon+1:]
}

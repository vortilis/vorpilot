// evaluate_nodes.go: version skew. Per step, the nodes as they are now: a
// kubelet (or kube-proxy) further behind the step's target than the
// platform allows blocks the step; on EKS a node off the control plane's minor
// is a warning, as AWS asks nodes to match before each update.
package upgrade

import (
	"fmt"
	"sort"
	"strings"
)

// nodeVersions judges the kubelets of every node, step by step.
func (e *evaluation) nodeVersions() {
	for _, step := range e.steps {
		window := e.rules.NodeWindow(step.To)
		oldest := step.To.Add(-window)
		var tooOld, offMinor []NodeFacts
		for _, node := range e.facts.Nodes {
			if node.KubeletMinor.IsZero() {
				continue
			}
			switch {
			case node.KubeletMinor.Less(oldest):
				tooOld = append(tooOld, node)
			case e.rules.NodesMatchBeforeUpdate && node.PoolKind != PoolAutoMode && node.KubeletMinor.Less(step.From):
				offMinor = append(offMinor, node)
			}
		}
		if len(tooOld) > 0 {
			finding := Finding{
				Check: CheckNodeVersions, Severity: SeverityBlocker, Step: step.To,
				Title: fmt.Sprintf("Nodes too old for %s", step.To),
				Detail: fmt.Sprintf("%s. A %s control plane supports kubelets from %s.",
					describeNodes(tooOld), step.To, oldest),
				Action: fmt.Sprintf("Upgrade these nodes to %s or newer.", oldest),
				Timing: TimingBeforeControlPlane,
			}
			addNodes(&finding, tooOld)
			e.add(finding)
		}
		if len(offMinor) > 0 {
			finding := Finding{
				Check: CheckNodeVersions, Severity: SeverityWarning, Step: step.To,
				Title: fmt.Sprintf("Nodes not on %s", step.From),
				Detail: fmt.Sprintf("%s. AWS asks nodes to run the control plane's minor before each update.",
					describeNodes(offMinor)),
				Action: fmt.Sprintf("Upgrade these nodes to %s.", step.From),
				Timing: TimingBeforeControlPlane,
			}
			if hasPoolKind(offMinor, PoolFargate) {
				finding.Detail += " A Fargate pod moves to the new version when it is deleted and recreated."
			}
			addNodes(&finding, offMinor)
			e.add(finding)
		}
	}
}

// describeNodes is "Kubelet 1.29 on 3 nodes (pools a, b)".
func describeNodes(nodes []NodeFacts) string {
	versions := map[string]bool{}
	pools := map[string]bool{}
	for _, node := range nodes {
		versions[node.KubeletMinor.String()] = true
		if node.Pool != "" {
			pools[node.Pool] = true
		}
	}
	text := fmt.Sprintf("Kubelet %s on %d %s", strings.Join(sortedKeys(versions), ", "), len(nodes), plural(len(nodes), "node", "nodes"))
	if len(pools) > 0 {
		text += fmt.Sprintf(" (%s %s)", plural(len(pools), "pool", "pools"), strings.Join(sortedKeys(pools), ", "))
	}
	return text
}

func addNodes(finding *Finding, nodes []NodeFacts) {
	for _, node := range nodes {
		finding.addObject(ObjectRef{Kind: "Node", ResourceType: "nodes", Name: node.Name})
	}
}

func hasPoolKind(nodes []NodeFacts, kind PoolKind) bool {
	for _, node := range nodes {
		if node.PoolKind == kind {
			return true
		}
	}
	return false
}

// kubeProxy judges the kube-proxy DaemonSet's version, step by step.
func (e *evaluation) kubeProxy() {
	proxy := e.facts.KubeProxyDaemonSet
	if !proxy.Found || proxy.Minor.IsZero() {
		return
	}
	for _, step := range e.steps {
		oldest := step.To.Add(-e.rules.NodeWindow(step.To))
		if !proxy.Minor.Less(oldest) {
			continue
		}
		e.add(Finding{
			Check: CheckKubeProxy, Severity: SeverityBlocker, Step: step.To,
			Title:   fmt.Sprintf("kube-proxy too old for %s", step.To),
			Detail:  fmt.Sprintf("The kube-proxy DaemonSet runs %s (%s); a %s control plane supports kube-proxy from %s.", proxy.Minor, proxy.Image, step.To, oldest),
			Action:  fmt.Sprintf("Update kube-proxy to %s or newer.", oldest),
			Timing:  TimingBeforeControlPlane,
			Objects: []ObjectRef{{Kind: "DaemonSet", ResourceType: resourceKey("apps", "daemonsets"), Namespace: kubeSystem, Name: kubeProxyName}},
		})
		return // the first step it blocks says it all
	}
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

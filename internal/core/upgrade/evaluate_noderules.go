// evaluate_noderules.go: the node rules (noderules.go) and kube-proxy's mode
// on the path. A step rule's finding sits on the step that brings the change;
// when the control plane is past it but some nodes are not, it is about the
// cluster as it is, due before those nodes are upgraded. A rule may hide its
// nodes from the rules of later steps (nodeRule.hidesLater). A dated rule is
// about the cluster as it is. One finding per rule: its nodes by pool and
// build in the evidence, the nodes themselves in the objects.
package upgrade

import (
	"fmt"
	"sort"
	"strings"
)

// kube-proxy's IPVS mode: deprecated in 1.35, its removal planned for 1.40
// (kubernetes.io/blog/2026/11/16/ipvs-removal/, KEP-5495).
var kubeProxyIPVSDeprecated = Minor{Major: 1, Minor: 35}

const kubeProxyIPVSChecked = "2026-12-13"

// stepFor places a change that takes effect at minor: on the step that
// upgrades to it; zero when the control plane is already there (the change
// waits on the nodes, or has happened); ok=false past the path.
func (e *evaluation) stepFor(minor Minor) (Minor, bool) {
	if !e.current.Less(minor) {
		return Minor{}, true
	}
	if _, ok := e.stepOf(minor); ok {
		return minor, true
	}
	return Minor{}, false
}

// nodeRules judges every rule of the cluster's platform.
func (e *evaluation) nodeRules() {
	hidden := e.hiddenNodes()
	for i := range nodeRules {
		rule := &nodeRules[i]
		if !rule.appliesTo(e.facts.Platform) {
			continue
		}
		if rule.step.IsZero() {
			e.datedNodeRule(rule)
		} else {
			e.stepNodeRule(rule, hidden)
		}
	}
}

// hiddenNodes maps each node a hidesLater rule finds on the path to the
// earliest such rule's step: rules of later steps leave the node out.
func (e *evaluation) hiddenNodes() map[string]Minor {
	hidden := map[string]Minor{}
	for i := range nodeRules {
		rule := &nodeRules[i]
		if !rule.hidesLater || !rule.appliesTo(e.facts.Platform) {
			continue
		}
		if _, ok := e.stepFor(rule.step); !ok {
			continue
		}
		for _, node := range e.stepNodes(rule) {
			if step, ok := hidden[node.Name]; !ok || rule.step.Less(step) {
				hidden[node.Name] = rule.step
			}
		}
	}
	return hidden
}

// stepNodes are the nodes a step rule is about: older than its step, and a match.
func (e *evaluation) stepNodes(rule *nodeRule) []NodeFacts {
	var nodes []NodeFacts
	for _, node := range e.facts.Nodes {
		if !node.KubeletMinor.IsZero() && node.KubeletMinor.Less(rule.step) && rule.match(node) {
			nodes = append(nodes, node)
		}
	}
	return nodes
}

// stepNodeRule judges a rule that a kubelet minor turns on, without the
// nodes an earlier step's rule hides.
func (e *evaluation) stepNodeRule(rule *nodeRule, hidden map[string]Minor) {
	step, ok := e.stepFor(rule.step)
	if !ok {
		return
	}
	var nodes []NodeFacts
	for _, node := range e.stepNodes(rule) {
		if hiddenBy, ok := hidden[node.Name]; !ok || !hiddenBy.Less(rule.step) {
			nodes = append(nodes, node)
		}
	}
	if len(nodes) == 0 {
		return
	}
	finding := Finding{
		Check: rule.check, Severity: rule.severity, Step: step, Timing: rule.timing,
		Title: rule.title, Detail: rule.detail, Action: rule.action,
	}
	if step.IsZero() && rule.timing == TimingBeforeControlPlane {
		// The control plane is past the step: what was due before it has
		// happened already.
		finding.Timing = TimingNone
		finding.Detail, finding.Action = firstNonEmpty(rule.pastDetail, rule.detail), firstNonEmpty(rule.pastAction, rule.action)
	}
	e.add(withNodes(finding, nodes, rule.describe))
}

// datedNodeRule judges a rule a provider's end of support turns on: Info
// before the date, a Warning from it.
func (e *evaluation) datedNodeRule(rule *nodeRule) {
	var nodes []NodeFacts
	for _, node := range e.facts.Nodes {
		if rule.match(node) {
			nodes = append(nodes, node)
		}
	}
	if len(nodes) == 0 {
		return
	}
	finding := Finding{
		Check: rule.check, Severity: SeverityInfo,
		Title:  fmt.Sprintf("%s: support ends on %s", rule.title, day(rule.ends)),
		Detail: rule.detail, Action: rule.action,
	}
	if !e.now.Before(rule.ends) {
		finding.Severity = SeverityWarning
		finding.Title = fmt.Sprintf("%s: support ended on %s", rule.title, day(rule.ends))
	}
	e.add(withNodes(finding, nodes, rule.describe))
}

// withNodes lists nodes in finding: one evidence line per pool and build,
// the nodes as objects.
func withNodes(finding Finding, nodes []NodeFacts, describe func(NodeFacts) string) Finding {
	if describe == nil {
		describe = describeNode
	}
	type groupKey struct{ pool, text string }
	counts := map[groupKey]int{}
	for _, node := range nodes {
		counts[groupKey{node.Pool, describe(node)}]++
	}
	addNodes(&finding, nodes)
	keys := make([]groupKey, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].pool != keys[j].pool {
			return keys[i].pool < keys[j].pool
		}
		return keys[i].text < keys[j].text
	})
	for _, key := range keys {
		count := counts[key]
		nodesText := fmt.Sprintf("%d %s", count, plural(count, "node", "nodes"))
		if key.pool != "" {
			finding.Evidence = append(finding.Evidence, fmt.Sprintf("Pool %s, %s: %s.", key.pool, nodesText, key.text))
		} else {
			finding.Evidence = append(finding.Evidence, fmt.Sprintf("%s: %s.", upperFirst(nodesText), key.text))
		}
	}
	return finding
}

func upperFirst(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

// kubeProxyMode judges the mode of the kube-proxy DaemonSet.
func (e *evaluation) kubeProxyMode() {
	proxy := e.facts.KubeProxyDaemonSet
	if !proxy.Found || proxy.Mode != "ipvs" {
		return
	}
	step, ok := e.stepFor(kubeProxyIPVSDeprecated)
	if !ok {
		return
	}
	e.add(Finding{
		Check: CheckKubeProxyMode, Severity: SeverityInfo, Step: step,
		Title:  "kube-proxy runs in IPVS mode",
		Detail: "The IPVS mode of kube-proxy is deprecated from 1.35, and its removal is planned for 1.40.",
		Action: "Plan a move to the nftables mode (Kubernetes 1.36 or later, node kernel 5.13 or later: change the mode and restart kube-proxy), " +
			"or else to the iptables mode (change the mode and reboot each node).",
		Objects: []ObjectRef{{Kind: "DaemonSet", ResourceType: resourceKey("apps", "daemonsets"), Namespace: kubeSystem, Name: kubeProxyName}},
	})
}

// nodeRulesCoverage is the coverage of the node rule checks: what the nodes'
// list read, the runtime rules not applying where the platform ships the
// runtime, the OS rules only where the platform has some, and the kubelets
// asked for their cgroup version — among the nodes that were read.
func (e *evaluation) nodeRulesCoverage() []Coverage {
	nodes := e.facts.NodesCoverage
	runtime := withCheck(nodes, CheckNodeRuntime)
	if e.facts.Platform == PlatformK3s || e.facts.Platform == PlatformRKE2 {
		runtime = Coverage{Check: CheckNodeRuntime, State: CoverageNotApplicable,
			Note: e.facts.Platform.Title() + " ships containerd in its own binary: an upgrade brings the runtime with it."}
	}
	osRules := withCheck(nodes, CheckNodeOS)
	if !e.hasNodeRules(CheckNodeOS) {
		osRules = Coverage{Check: CheckNodeOS, State: CoverageNotApplicable, Note: "The node OS rules cover EKS, AKS and GKE images."}
	}
	if e.facts.Platform == PlatformAKS {
		osRules.Note = strings.TrimSpace(osRules.Note + " " + noSKUNote(e.facts.Nodes))
	}
	return []Coverage{runtime, cgroupCoverageOf(e.facts.CgroupsCoverage, nodes, len(e.facts.Nodes)), osRules}
}

// noSKUNote counts the AKS nodes an OS SKU rule would judge (aksSKUQuestion)
// that do not say which OS SKU their pool asked for.
func noSKUNote(nodes []NodeFacts) string {
	count := 0
	for _, node := range nodes {
		if node.OSSKU == "" && aksSKUQuestion(node) {
			count++
		}
	}
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("%d Linux %s no %s label: the OS SKU rules could not judge %s.",
		count, plural(count, "node carries", "nodes carry"), labelAKSOSSKU, plural(count, "it", "them"))
}

// cgroupCoverageOf bounds the kubelets' coverage by the nodes': the kubelets
// asked are picked among the nodes read, so without them it says nothing, and
// with some of them it is partial at best.
func cgroupCoverageOf(cgroups, nodes Coverage, read int) Coverage {
	coverage := withCheck(cgroups, CheckNodeCgroup)
	nodes = withCheck(nodes, CheckNodeCgroup)
	switch {
	case nodes.State == CoverageChecked:
		return coverage
	case read == 0:
		return nodes
	case coverage.State == CoverageChecked || coverage.State == CoverageNotApplicable:
		coverage.State = CoveragePartial
	}
	coverage.Note = strings.TrimSpace("Nodes: " + nodes.Note + " " + coverage.Note)
	return coverage
}

// hasNodeRules: some rule of check is about the cluster's platform.
func (e *evaluation) hasNodeRules(check CheckID) bool {
	for i := range nodeRules {
		if nodeRules[i].check == check && nodeRules[i].appliesTo(e.facts.Platform) {
			return true
		}
	}
	return false
}

// evaluate_drain.go: what keeps nodes from being drained when they are
// upgraded after the control plane. These findings do not depend on the
// target: they are about the cluster as it is, due before the node upgrade.
// How bad a stuck drain is depends on the platform (platform.go): EKS managed
// node groups and AKS fail the upgrade, GKE evicts after an hour per node,
// kubectl drain waits forever.
package upgrade

import (
	"fmt"
	"sort"
	"strings"
)

// drain judges the PDBs, the pods and the node-local volumes.
func (e *evaluation) drain() {
	e.pdbs()
	e.drainPods()
	e.localVolumes()
}

// stuckDrain is the severity and the platform's words for a pod a drain can
// never evict.
func (e *evaluation) stuckDrain() (Severity, string) {
	switch {
	case e.rules.DrainForcesAfterTimeout:
		return SeverityWarning, "GKE waits up to an hour on each node, then evicts the pods anyway."
	case e.facts.Platform == PlatformEKS:
		return SeverityBlocker, "A managed node group update waits 15 minutes for such a pod, then fails unless forced; forcing deletes the pod."
	case e.facts.Platform == PlatformAKS:
		return SeverityBlocker, "By default the upgrade fails on a node it cannot drain."
	}
	return SeverityBlocker, "Draining the node waits on such a pod indefinitely."
}

// pdbs judges the budgets that allow no disruption now: one that never can
// (it asks every selected pod to stay up) blocks; one waiting on unhealthy
// pods is a warning.
func (e *evaluation) pdbs() {
	severity, platformNote := e.stuckDrain()
	never := Finding{
		Check: CheckDrainPDB, Severity: severity, Timing: TimingBeforeNodes,
		Title:  "PodDisruptionBudgets that never allow an eviction",
		Detail: "These budgets ask every selected pod to stay up (minAvailable equal to the replicas, or maxUnavailable 0). " + platformNote,
		Action: "Lower minAvailable, raise maxUnavailable or add replicas.",
	}
	now := Finding{
		Check: CheckDrainPDB, Severity: SeverityWarning, Timing: TimingBeforeNodes,
		Title:  "PodDisruptionBudgets that allow no eviction right now",
		Detail: "Some selected pods are not healthy, so these budgets allow no disruption until the pods recover.",
		Action: "Fix the unhealthy pods.",
	}
	resourceType := e.facts.Served.ResourceType(pdbGVK)
	for _, pdb := range e.facts.Drain.PDBs {
		if pdb.ExpectedPods == 0 || pdb.Stale || pdb.DisruptionsAllowed > 0 {
			continue
		}
		ref := ObjectRef{Kind: "PodDisruptionBudget", ResourceType: resourceType, Namespace: pdb.Namespace, Name: pdb.Name}
		if pdb.DesiredHealthy >= pdb.ExpectedPods {
			never.addObject(ref)
		} else {
			now.addObject(ref)
		}
	}
	for _, finding := range []Finding{never, now} {
		if len(finding.Objects) > 0 {
			e.add(finding)
		}
	}
}

// drainPods judges pods a drain cannot move cleanly.
func (e *evaluation) drainPods() {
	drain := e.facts.Drain
	if drain.MultiPDBCount > 0 {
		severity, platformNote := e.stuckDrain()
		finding := Finding{
			Check: CheckDrainPods, Severity: severity, Timing: TimingBeforeNodes,
			Title:  "Pods selected by more than one PodDisruptionBudget",
			Detail: "The eviction API refuses a pod that more than one budget selects. " + platformNote + " Budgets: " + multiPDBNames(drain.MultiPDB) + ".",
			Action: "Change the budgets' selectors so each pod matches one budget.",
		}
		for _, pod := range drain.MultiPDB {
			finding.addObject(pod.Pod)
		}
		finding.MoreObjects += drain.MultiPDBCount - len(drain.MultiPDB)
		e.add(finding)
	}
	if drain.NakedCount > 0 {
		e.add(Finding{
			Check: CheckDrainPods, Severity: SeverityWarning, Timing: TimingBeforeNodes,
			Title:   "Pods no controller owns",
			Detail:  "Draining a node deletes these pods, and nothing recreates them.",
			Action:  "Run them under a Deployment, StatefulSet or Job, or recreate them after the node upgrade.",
			Objects: drain.Naked, MoreObjects: drain.NakedCount - len(drain.Naked),
		})
	}
	if drain.DoNotDisruptCount > 0 && e.hasKarpenterNodes() {
		e.add(Finding{
			Check: CheckDrainPods, Severity: SeverityWarning, Timing: TimingBeforeNodes,
			Title:   "Pods that keep Karpenter from replacing their nodes",
			Detail:  "Karpenter replaces nodes after a control plane upgrade, but not nodes running pods annotated karpenter.sh/do-not-disrupt.",
			Action:  "Remove the annotation, or move the pods.",
			Objects: drain.DoNotDisrupt, MoreObjects: drain.DoNotDisruptCount - len(drain.DoNotDisrupt),
		})
	}
}

func (e *evaluation) hasKarpenterNodes() bool {
	for _, node := range e.facts.Nodes {
		if node.PoolKind == PoolKarpenter || node.PoolKind == PoolAutoMode {
			return true
		}
	}
	return false
}

// multiPDBNames lists the budgets of the sampled pods, a few at most.
func multiPDBNames(pods []MultiPDBPod) string {
	const shown = 5
	set := map[string]bool{}
	for _, pod := range pods {
		for _, name := range pod.PDBs {
			set[pod.Pod.Namespace+"/"+name] = true
		}
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > shown {
		return strings.Join(names[:shown], ", ") + fmt.Sprintf(" and %d more", len(names)-shown)
	}
	return strings.Join(names, ", ")
}

// localVolumes judges pods on node-bound volumes; only where a node upgrade
// replaces the node (the collector does not run elsewhere).
func (e *evaluation) localVolumes() {
	drain := e.facts.Drain
	if !e.rules.ReplacesNodes || drain.LocalVolumeCount == 0 {
		return
	}
	finding := Finding{
		Check: CheckDrainVolumes, Severity: SeverityBlocker, Timing: TimingBeforeNodes,
		Title:  "Pods on node-local volumes",
		Detail: fmt.Sprintf("A node upgrade on %s replaces the node: the data on these volumes stays behind, and the pods cannot start elsewhere.", e.facts.Platform.Title()),
		Action: "Move the data to network storage, or back it up and recreate the volumes.",
	}
	for _, pod := range drain.LocalVolume {
		finding.addObject(pod.Pod)
	}
	finding.MoreObjects += drain.LocalVolumeCount - len(drain.LocalVolume)
	e.add(finding)
}

// collect_drain.go: what decides whether nodes drain — every
// PodDisruptionBudget (their selectors, to find pods several select) and the
// running pods as metadata only (owners, labels, annotations). The pods on
// node-bound volumes come from the volume pass (collect_storage.go).
package upgrade

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	mirrorPodAnnotation    = "kubernetes.io/config.mirror"
	doNotDisruptAnnotation = "karpenter.sh/do-not-disrupt"
	hostnameLabel          = "kubernetes.io/hostname"
	// runningPods leaves out pods a drain does not touch.
	runningPods = "status.phase!=Succeeded,status.phase!=Failed"
)

// pdbSelector is a budget's selector, to match pods against.
type pdbSelector struct {
	namespace string
	name      string
	selector  labels.Selector
}

// collectDrain reads the budgets and the pods.
func collectDrain(ctx context.Context, src Sources, served ServedAPIs, opts Options) DrainFacts {
	var drain DrainFacts
	selectors := collectPDBs(ctx, src, opts, &drain)
	collectPodsMetadata(ctx, src, selectors, served, opts, &drain)
	if drain.PDBCoverage.State != CoverageChecked && drain.PodsCoverage.State == CoverageChecked {
		drain.PodsCoverage.State = CoveragePartial
		drain.PodsCoverage.Note = "Pods several budgets select were not looked for: the PodDisruptionBudgets could not be read."
	}
	return drain
}

// collectPDBs reads every budget: the stuck ones into drain, every selector out.
func collectPDBs(ctx context.Context, src Sources, opts Options, drain *DrainFacts) []pdbSelector {
	var selectors []pdbSelector
	list := metav1.ListOptions{Limit: opts.PageSize}
	scanned := 0
	for {
		page, err := src.Core.PolicyV1().PodDisruptionBudgets("").List(ctx, list)
		if err != nil {
			drain.PDBCoverage = partialOf(err, "list PodDisruptionBudgets", scanned, scanned)
			return selectors
		}
		for i := range page.Items {
			pdb := &page.Items[i]
			scanned++
			if selector, err := metav1.LabelSelectorAsSelector(pdb.Spec.Selector); err == nil {
				selectors = append(selectors, pdbSelector{namespace: pdb.Namespace, name: pdb.Name, selector: selector})
			}
			if pdb.Status.DisruptionsAllowed > 0 {
				continue
			}
			drain.PDBs = append(drain.PDBs, PDBFacts{
				Namespace: pdb.Namespace, Name: pdb.Name,
				ExpectedPods: pdb.Status.ExpectedPods, CurrentHealthy: pdb.Status.CurrentHealthy,
				DesiredHealthy: pdb.Status.DesiredHealthy, DisruptionsAllowed: pdb.Status.DisruptionsAllowed,
				Stale: pdb.Status.ObservedGeneration < pdb.Generation,
			})
		}
		if page.Continue == "" {
			drain.PDBCoverage = Coverage{State: CoverageChecked, Scanned: scanned, Total: scanned}
			return selectors
		}
		list.Continue = page.Continue
	}
}

// collectPodsMetadata reads the running pods' metadata: pods several budgets
// select, pods no controller owns, pods Karpenter will not disrupt.
func collectPodsMetadata(ctx context.Context, src Sources, selectors []pdbSelector, served ServedAPIs, opts Options, drain *DrainFacts) {
	if src.Metadata == nil {
		drain.PodsCoverage = Coverage{State: CoverageNoData, Note: "No client to list pods."}
		return
	}
	byNamespace := map[string][]pdbSelector{}
	for _, selector := range selectors {
		byNamespace[selector.namespace] = append(byNamespace[selector.namespace], selector)
	}
	podType := served.ResourceType(schema.GroupVersionKind{Version: "v1", Kind: "Pod"})
	list := metav1.ListOptions{Limit: opts.PageSize, FieldSelector: runningPods}
	scanned := 0
	for {
		page, err := src.Metadata.Resource(podsGVR).Namespace("").List(ctx, list)
		if err != nil {
			drain.PodsCoverage = partialOf(err, "list pods", scanned, scanned)
			return
		}
		for i := range page.Items {
			scanned++
			recordPod(&page.Items[i].ObjectMeta, byNamespace, podType, drain)
		}
		if page.Continue == "" {
			drain.PodsCoverage = Coverage{State: CoverageChecked, Scanned: scanned, Total: scanned}
			return
		}
		if scanned >= opts.ObjectLimit {
			drain.PodsCoverage = Coverage{State: CoveragePartial, Note: "Too many pods to read them all.",
				Scanned: scanned, Total: scanned + remaining(page.RemainingItemCount)}
			return
		}
		list.Continue = page.Continue
	}
}

// recordPod adds a running pod to what it makes hard to drain: selected by
// several budgets, owned by no controller (mirror pods are the kubelet's),
// annotated for Karpenter not to disrupt.
func recordPod(pod *metav1.ObjectMeta, byNamespace map[string][]pdbSelector, podType string, drain *DrainFacts) {
	ref := ObjectRef{Kind: "Pod", ResourceType: podType, Namespace: pod.Namespace, Name: pod.Name}
	var matched []string
	podLabels := labels.Set(pod.Labels)
	for _, selector := range byNamespace[pod.Namespace] {
		if selector.selector.Matches(podLabels) {
			matched = append(matched, selector.name)
		}
	}
	if len(matched) > 1 {
		drain.MultiPDBCount++
		if len(drain.MultiPDB) < maxObjects {
			drain.MultiPDB = append(drain.MultiPDB, MultiPDBPod{Pod: ref, PDBs: matched})
		}
	}
	if metav1.GetControllerOfNoCopy(pod) == nil && pod.Annotations[mirrorPodAnnotation] == "" {
		drain.NakedCount++
		drain.Naked = appendCapped(drain.Naked, ref)
	}
	if pod.Annotations[doNotDisruptAnnotation] == "true" {
		drain.DoNotDisruptCount++
		drain.DoNotDisrupt = appendCapped(drain.DoNotDisrupt, ref)
	}
}

// appendCapped appends ref while the list is under maxObjects.
func appendCapped(list []ObjectRef, ref ObjectRef) []ObjectRef {
	if len(list) >= maxObjects {
		return list
	}
	return append(list, ref)
}

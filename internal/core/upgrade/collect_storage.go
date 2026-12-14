// collect_storage.go: the PersistentVolumes, read once for two checks — the
// removed in-tree plugins they use (volumeplugins.go) and, where a node
// upgrade replaces the node, the pods on node-bound ones (the drain check:
// full pods, but only in the namespaces that have such volumes) — then the
// StorageClasses and the CSI drivers. Only counts and a few objects are kept.
package upgrade

import (
	"context"
	"slices"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
)

var (
	pvGVK           = schema.GroupVersionKind{Version: "v1", Kind: "PersistentVolume"}
	storageClassGVK = schema.GroupVersionKind{Group: "storage.k8s.io", Version: "v1", Kind: "StorageClass"}
)

// localVolumes is the drain check's share of the volume pass: the pods on
// node-bound volumes, and how far the search got.
type localVolumes struct {
	pods     []LocalVolumePod
	count    int
	coverage Coverage
}

// pvPass is what one read of the PersistentVolumes gave the drain check.
type pvPass struct {
	// claims maps namespace → claim → the node-local volume bound to it.
	claims   map[string]map[string]localClaim
	coverage Coverage
	err      error
}

// localClaim is a claim bound to a node-local volume.
type localClaim struct {
	pv   string
	node string
}

// collectStorage reads the volumes, the StorageClasses and the CSI drivers,
// then — only where rules say a node upgrade replaces the node — the pods on
// node-bound volumes: last, so that search, the slow part, spends only its
// own time and never leaves the CSI drivers unread.
func collectStorage(ctx context.Context, src Sources, served ServedAPIs, rules Rules, opts Options) (VolumeFacts, Coverage, localVolumes) {
	volumes := VolumeFacts{InTree: map[string]*InTreeUse{}, Drivers: map[string]bool{}}
	pass := scanPersistentVolumes(ctx, src.Core, served, rules.ReplacesNodes, opts, &volumes)
	classes := scanStorageClasses(ctx, src.Core, served, opts, &volumes)
	drivers := listCSIDrivers(ctx, src.Core, opts, &volumes)
	local := localVolumes{coverage: Coverage{State: CoverageNotApplicable, Note: "Node upgrades on this platform keep the node and its volumes."}}
	if rules.ReplacesNodes {
		local = podsOnLocalVolumes(ctx, src, pass, opts)
	}
	return volumes, storageCoverage(pass.coverage, classes, drivers), local
}

// use is the plugin's InTreeUse, made on first use.
func (v *VolumeFacts) use(field string) *InTreeUse {
	use := v.InTree[field]
	if use == nil {
		use = &InTreeUse{}
		v.InTree[field] = use
	}
	return use
}

// scanPersistentVolumes reads every PersistentVolume, a page at a time: the
// in-tree plugins into volumes, and with local the claims bound to node-local
// volumes.
func scanPersistentVolumes(ctx context.Context, core kubernetes.Interface, served ServedAPIs, local bool, opts Options, volumes *VolumeFacts) pvPass {
	pass := pvPass{claims: map[string]map[string]localClaim{}}
	pvType := served.ResourceType(pvGVK)
	list := metav1.ListOptions{Limit: opts.PageSize}
	scanned := 0
	for {
		page, err := core.CoreV1().PersistentVolumes().List(ctx, list)
		if err != nil {
			pass.err = err
			pass.coverage = partialOf(err, "list PersistentVolumes", scanned, scanned)
			return pass
		}
		for i := range page.Items {
			pv := &page.Items[i]
			scanned++
			if field := inTreeOfVolume(&pv.Spec.PersistentVolumeSource); field != "" {
				use := volumes.use(field)
				use.VolumeCount++
				if len(use.Volumes) < maxObjects {
					use.Volumes = append(use.Volumes, ObjectRef{Kind: "PersistentVolume", ResourceType: pvType, Name: pv.Name})
				}
			}
			if local {
				recordLocalClaim(pv, pass.claims)
			}
		}
		if page.Continue == "" {
			volumes.PVsRead = true
			pass.coverage = Coverage{State: CoverageChecked, Scanned: scanned, Total: scanned}
			return pass
		}
		if scanned >= opts.ObjectLimit {
			pass.coverage = Coverage{State: CoveragePartial, Note: "Too many PersistentVolumes to read them all.",
				Scanned: scanned, Total: scanned + remaining(page.RemainingItemCount)}
			return pass
		}
		list.Continue = page.Continue
	}
}

// recordLocalClaim adds a bound node-local volume's claim to claims.
func recordLocalClaim(pv *corev1.PersistentVolume, claims map[string]map[string]localClaim) {
	node, local := nodeOfVolume(pv)
	if !local || pv.Spec.ClaimRef == nil || pv.Status.Phase != corev1.VolumeBound {
		return
	}
	ref := pv.Spec.ClaimRef
	if claims[ref.Namespace] == nil {
		claims[ref.Namespace] = map[string]localClaim{}
	}
	claims[ref.Namespace][ref.Name] = localClaim{pv: pv.Name, node: node}
}

// nodeOfVolume: whether a volume is bound to one node, and which.
func nodeOfVolume(pv *corev1.PersistentVolume) (string, bool) {
	node := ""
	if affinity := pv.Spec.NodeAffinity; affinity != nil && affinity.Required != nil {
		for _, term := range affinity.Required.NodeSelectorTerms {
			for _, expression := range term.MatchExpressions {
				if expression.Key == hostnameLabel && len(expression.Values) > 0 {
					node = expression.Values[0]
				}
			}
		}
	}
	return node, node != "" || pv.Spec.Local != nil || pv.Spec.HostPath != nil
}

// podsOnLocalVolumes finds the pods on the claims of pass. A namespace that
// refuses its pods costs that namespace only.
func podsOnLocalVolumes(ctx context.Context, src Sources, pass pvPass, opts Options) localVolumes {
	var local localVolumes
	if pass.err != nil {
		local.coverage = coverageOf(pass.err, "list PersistentVolumes")
		return local
	}
	var failed []string
	var firstErr error
	for namespace, byClaim := range pass.claims {
		if err := podsOnClaims(ctx, src, namespace, byClaim, opts, &local); err != nil {
			failed = append(failed, namespace)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	switch {
	case len(failed) == 0:
		local.coverage = Coverage{State: CoverageChecked}
	case len(failed) == len(pass.claims):
		local.coverage = coverageOf(firstErr, "list the pods on node-local volumes")
	default:
		sort.Strings(failed)
		local.coverage = Coverage{State: CoveragePartial,
			Note: "Could not list the pods of namespaces " + strings.Join(failed, ", ") + "."}
	}
	if pass.coverage.State == CoveragePartial && local.coverage.State == CoverageChecked {
		local.coverage = Coverage{State: CoveragePartial, Note: pass.coverage.Note}
	}
	return local
}

// podsOnClaims records the running pods of namespace that mount the claims.
func podsOnClaims(ctx context.Context, src Sources, namespace string, byClaim map[string]localClaim, opts Options, local *localVolumes) error {
	list := metav1.ListOptions{Limit: opts.PageSize, FieldSelector: runningPods}
	for {
		page, err := src.Core.CoreV1().Pods(namespace).List(ctx, list)
		if err != nil {
			return err
		}
		for i := range page.Items {
			pod := &page.Items[i]
			claim, ok := localClaimOf(pod, byClaim)
			if !ok {
				continue
			}
			local.count++
			if len(local.pods) < maxObjects {
				local.pods = append(local.pods, LocalVolumePod{
					Pod: ObjectRef{Kind: "Pod", ResourceType: "pods", Namespace: pod.Namespace, Name: pod.Name},
					PV:  claim.pv, Node: claim.node,
				})
			}
		}
		if page.Continue == "" {
			return nil
		}
		list.Continue = page.Continue
	}
}

// localClaimOf is the first node-local claim a pod mounts.
func localClaimOf(pod *corev1.Pod, byClaim map[string]localClaim) (localClaim, bool) {
	for _, volume := range pod.Spec.Volumes {
		if volume.PersistentVolumeClaim == nil {
			continue
		}
		if claim, ok := byClaim[volume.PersistentVolumeClaim.ClaimName]; ok {
			return claim, true
		}
	}
	return localClaim{}, false
}

// scanStorageClasses records the StorageClasses with an in-tree provisioner,
// and which of them is the cluster's default.
func scanStorageClasses(ctx context.Context, core kubernetes.Interface, served ServedAPIs, opts Options, volumes *VolumeFacts) Coverage {
	classType := served.ResourceType(storageClassGVK)
	list := metav1.ListOptions{Limit: opts.PageSize}
	scanned := 0
	for {
		page, err := core.StorageV1().StorageClasses().List(ctx, list)
		if err != nil {
			return partialOf(err, "list StorageClasses", scanned, scanned)
		}
		for i := range page.Items {
			scanned++
			volumes.recordClass(&page.Items[i], classType)
		}
		if page.Continue == "" {
			return Coverage{State: CoverageChecked, Scanned: scanned, Total: scanned}
		}
		if scanned >= opts.ObjectLimit {
			return Coverage{State: CoveragePartial, Note: "Too many StorageClasses to read them all.",
				Scanned: scanned, Total: scanned + remaining(page.RemainingItemCount)}
		}
		list.Continue = page.Continue
	}
}

// recordClass adds a StorageClass to its in-tree plugin's use, if it has one.
func (v *VolumeFacts) recordClass(class *storagev1.StorageClass, classType string) {
	field := inTreeOfProvisioner(class.Provisioner)
	if field == "" {
		return
	}
	use := v.use(field)
	use.ClassCount++
	if len(use.Classes) < maxObjects {
		use.Classes = append(use.Classes, ObjectRef{Kind: "StorageClass", ResourceType: classType, Name: class.Name})
	}
	if !slices.Contains(use.Provisioners, class.Provisioner) {
		use.Provisioners = append(use.Provisioners, class.Provisioner)
	}
	if use.Default == "" && isDefaultClass(class) {
		use.Default = class.Name
	}
}

// Annotations that make a StorageClass the default (the beta one still
// honoured by the DefaultStorageClass admission plugin).
const (
	defaultClassAnnotation     = "storageclass.kubernetes.io/is-default-class"
	defaultClassAnnotationBeta = "storageclass.beta.kubernetes.io/is-default-class"
)

// isDefaultClass: the class is marked the cluster's default.
func isDefaultClass(class *storagev1.StorageClass) bool {
	return class.Annotations[defaultClassAnnotation] == "true" || class.Annotations[defaultClassAnnotationBeta] == "true"
}

// listCSIDrivers records the names of the CSIDriver objects; DriversRead only
// when all were read.
func listCSIDrivers(ctx context.Context, core kubernetes.Interface, opts Options, volumes *VolumeFacts) Coverage {
	list := metav1.ListOptions{Limit: opts.PageSize}
	for {
		page, err := core.StorageV1().CSIDrivers().List(ctx, list)
		if err != nil {
			return coverageOf(err, "list CSIDrivers")
		}
		for i := range page.Items {
			volumes.Drivers[page.Items[i].Name] = true
		}
		if page.Continue == "" {
			volumes.DriversRead = true
			return Coverage{State: CoverageChecked}
		}
		if len(volumes.Drivers) >= opts.ObjectLimit {
			return Coverage{State: CoverageNoData, Note: "Too many CSIDrivers to read them all."}
		}
		list.Continue = page.Continue
	}
}

// storageCoverage merges the three lists' coverage: checked when all were
// read, the PersistentVolumes' own state when neither they nor the
// StorageClasses were, partial otherwise.
func storageCoverage(volumes, classes, drivers Coverage) Coverage {
	merged := Coverage{State: CoverageChecked, Scanned: volumes.Scanned + classes.Scanned, Total: volumes.Total + classes.Total}
	var notes []string
	for _, part := range []struct {
		name     string
		coverage Coverage
	}{{"PersistentVolumes", volumes}, {"StorageClasses", classes}, {"CSI drivers", drivers}} {
		if part.coverage.State != CoverageChecked {
			merged.State = CoveragePartial
			notes = append(notes, part.name+": "+part.coverage.Note)
		}
	}
	if !readSome(volumes) && !readSome(classes) {
		merged.State = volumes.State
	}
	merged.Note = strings.Join(notes, " ")
	return merged
}

func readSome(coverage Coverage) bool {
	return coverage.State == CoverageChecked || coverage.State == CoveragePartial
}

// collect_writers.go: who wrote objects through a version the path removes.
// For every such version the cluster still serves, its objects are listed as
// metadata only (managedFields and annotations, no specs), a page at a time,
// through a version that is not deprecated — listing through the old one would
// itself count as a deprecated request in the metric.
//
// A managedFields entry is keyed by manager, operation, API version and
// subresource: an entry for the old version stays, with its old time, after
// the manager moves on. So an old-version entry counts only when it is the
// manager's newest for that operation and subresource; control-plane managers
// are left out (the API server writes its own bootstrap objects).
package upgrade

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/metadata"
)

const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// writerScan is one resource to list and the old versions to look for.
type writerScan struct {
	gvr      schema.GroupVersionResource // listed through this (not deprecated) version
	kind     string
	versions map[string]APIVersion // old group/version → its lifecycle
}

// collectWriters finds the writers of every removed version on the path
// (current, newest] and of versions deprecated by newest but removed later.
func collectWriters(ctx context.Context, client metadata.Interface, served ServedAPIs, current, newest Minor, opts Options) ([]WriterUse, Coverage) {
	if client == nil {
		return nil, Coverage{State: CoverageNoData, Note: "No client to list objects."}
	}
	scans, skipped := planWriterScans(served, current, newest)
	if len(scans) == 0 {
		coverage := Coverage{State: CoverageChecked, Note: "No version the path removes is served."}
		if len(skipped) > 0 {
			coverage = Coverage{State: CoveragePartial, Note: skippedNote(skipped)}
		}
		return nil, coverage
	}
	return runWriterScans(ctx, client, scans, skipped, opts)
}

// collectAddonWriters finds who writes the deprecated CRD versions: those the
// API server counted requests to, so the pass stays as small as the evidence
// that asks for it — or, when the metric could not be read, every deprecated
// served version (still bounded per resource), so a caller without the metric
// still learns who writes them.
func collectAddonWriters(ctx context.Context, client metadata.Interface, crds []CRDFacts, requests []DeprecatedRequest, metricRead bool, opts Options) ([]WriterUse, Coverage, bool) {
	if client == nil {
		return nil, Coverage{}, false
	}
	scans, skipped := planAddonScans(crds, requests, !metricRead)
	if len(scans) == 0 && len(skipped) == 0 {
		return nil, Coverage{}, false
	}
	uses, coverage := runWriterScans(ctx, client, scans, skipped, opts)
	return uses, coverage, true
}

// planAddonScans lists the custom resources to scan: a CRD's deprecated served
// version the metric names (every one with all), listed through a served
// version that is not deprecated (the storage version first). A CRD that
// serves only deprecated versions is skipped: listing through one would itself
// count as a deprecated request.
func planAddonScans(crds []CRDFacts, requests []DeprecatedRequest, all bool) ([]writerScan, []string) {
	requested := map[requestKey]bool{}
	for _, request := range requests {
		requested[requestKey{request.Group, request.Version, request.Resource, ""}] = true
	}
	var scans []writerScan
	var skipped []string
	for _, crd := range crds {
		versions := map[string]APIVersion{}
		for _, version := range crd.Versions {
			if version.Deprecated && version.Served && (all || requested[requestKey{crd.Group, version.Name, crd.Resource, ""}]) {
				gvk := schema.GroupVersionKind{Group: crd.Group, Version: version.Name, Kind: crd.Kind}
				versions[gvk.GroupVersion().String()] = APIVersion{GVK: gvk}
			}
		}
		if len(versions) == 0 {
			continue
		}
		target := listVersionOf(crd)
		if target == "" {
			skipped = append(skipped, crd.Name)
			continue
		}
		scans = append(scans, writerScan{
			gvr:  schema.GroupVersionResource{Group: crd.Group, Version: target, Resource: crd.Resource},
			kind: crd.Kind, versions: versions,
		})
	}
	return scans, skipped
}

// listVersionOf is the version to list a CRD's objects through: its storage
// version when served and not deprecated, else any such version.
func listVersionOf(crd CRDFacts) string {
	fallback := ""
	for _, version := range crd.Versions {
		if !version.Served || version.Deprecated {
			continue
		}
		if version.Storage {
			return version.Name
		}
		if fallback == "" {
			fallback = version.Name
		}
	}
	return fallback
}

// runWriterScans runs scans and says how far they got; skipped are the
// versions that could not be scanned at all.
func runWriterScans(ctx context.Context, client metadata.Interface, scans []writerScan, skipped []string, opts Options) ([]WriterUse, Coverage) {
	uses := map[string]*WriterUse{}
	scanned, total := 0, 0
	var problems []string
	var firstErr error
	for _, scan := range scans {
		n, t, err := scanWriters(ctx, client, scan, opts, uses)
		scanned += n
		total += t
		if err != nil {
			problems = append(problems, coverageOf(err, "list "+scan.gvr.Resource).Note)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if len(scans) > 0 && scanned == 0 && len(problems) == len(scans) {
		return nil, coverageOf(firstErr, "list the objects of deprecated versions")
	}
	coverage := Coverage{State: CoverageChecked, Scanned: scanned, Total: total}
	if len(problems) > 0 || len(skipped) > 0 || scanned < total {
		coverage.State = CoveragePartial
		coverage.Note = strings.TrimSpace(strings.Join(problems, " ") + " " + skippedNote(skipped))
	}
	return writerList(uses), coverage
}

// mergeWriterCoverage folds the add-on scan's coverage into the built-in one.
func mergeWriterCoverage(builtin, addon Coverage) Coverage {
	merged := builtin
	merged.Scanned += addon.Scanned
	merged.Total += addon.Total
	if addon.State != CoverageChecked {
		if merged.State == CoverageChecked {
			merged.State = CoveragePartial
		}
		merged.Note = strings.TrimSpace(merged.Note + " Custom resources: " + addon.Note)
	}
	return merged
}

func skippedNote(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}
	sort.Strings(skipped)
	return "Not scanned (served only through deprecated versions): " + strings.Join(skipped, ", ") + "."
}

// planWriterScans groups the removed versions to look for by the resource
// their objects live in, and the version to list it through.
func planWriterScans(served ServedAPIs, current, newest Minor) ([]writerScan, []string) {
	table := lifecycle()
	byResource := map[schema.GroupVersionResource]*writerScan{}
	var skipped []string
	for _, entry := range table.versions {
		if !current.Less(entry.Removed) {
			continue
		}
		deprecatedByNewest := !entry.Deprecated.IsZero() && !newest.Less(entry.Deprecated)
		if newest.Less(entry.Removed) && !deprecatedByNewest {
			continue
		}
		if !served.Serves(entry.GVK) {
			continue // nobody can use a version the cluster does not serve
		}
		target, ok := listableTarget(served, table, entry)
		if !ok {
			skipped = append(skipped, gvrText(entry.GVK.GroupVersion().WithResource(served.resources[entry.GVK].name)))
			continue
		}
		scan := byResource[target.gvr]
		if scan == nil {
			scan = &target
			scan.versions = map[string]APIVersion{}
			byResource[target.gvr] = scan
		}
		scan.versions[entry.GVK.GroupVersion().String()] = entry
	}
	scans := make([]writerScan, 0, len(byResource))
	for _, scan := range byResource {
		scans = append(scans, *scan)
	}
	sort.Slice(scans, func(i, j int) bool { return scans[i].gvr.String() < scans[j].gvr.String() })
	return scans, skipped
}

// listableTarget finds a version that is not in the lifecycle table to list
// the entry's objects through: the group's preferred version of the target
// kind, else any other such version.
func listableTarget(served ServedAPIs, table *apiTable, entry APIVersion) (writerScan, bool) {
	target := entry.TargetGroupKind()
	candidates := []schema.GroupVersionKind{target.WithVersion(served.Preferred[target.Group])}
	for gvk := range served.resources {
		if gvk.GroupKind() == target {
			candidates = append(candidates, gvk)
		}
	}
	for _, gvk := range candidates {
		resource, ok := served.resources[gvk]
		if !ok || !resource.can("list") {
			continue
		}
		if _, inTable := table.lookup(gvk); inTable {
			continue // deprecated itself: listing through it counts in the metric
		}
		return writerScan{gvr: gvk.GroupVersion().WithResource(resource.name), kind: gvk.Kind}, true
	}
	return writerScan{}, false
}

// scanWriters lists one resource's metadata and records the writers of its
// removed versions; returns the objects scanned and the total.
func scanWriters(ctx context.Context, client metadata.Interface, scan writerScan, opts Options, uses map[string]*WriterUse) (int, int, error) {
	list := metav1.ListOptions{Limit: opts.PageSize}
	scanned := 0
	for {
		page, err := client.Resource(scan.gvr).List(ctx, list)
		if err != nil {
			return scanned, scanned, err
		}
		for i := range page.Items {
			recordWriters(&page.Items[i].ObjectMeta, scan, uses)
		}
		scanned += len(page.Items)
		if page.Continue == "" {
			return scanned, scanned, nil
		}
		if scanned >= opts.ObjectLimit {
			return scanned, scanned + remaining(page.RemainingItemCount), nil
		}
		list.Continue = page.Continue
	}
}

// recordWriters adds an object's writers of removed versions to uses.
func recordWriters(object *metav1.ObjectMeta, scan writerScan, uses map[string]*WriterUse) {
	ref := ObjectRef{Kind: scan.kind, ResourceType: resourceKey(scan.gvr.Group, scan.gvr.Resource), Namespace: object.Namespace, Name: object.Name}
	for i := range object.ManagedFields {
		entry := &object.ManagedFields[i]
		version, ok := scan.versions[entry.APIVersion]
		if !ok || isControlPlaneManager(entry.Manager) || movedOn(object.ManagedFields, entry) {
			continue
		}
		key := fmt.Sprintf("mf|%s|%s|%s|%s|%s", entry.APIVersion, version.GVK.Kind, entry.Manager, entry.Operation, entry.Subresource)
		use := useOf(uses, key, WriterUse{Version: version, Manager: entry.Manager, Operation: string(entry.Operation), Subresource: entry.Subresource})
		use.Count++
		if entry.Time != nil && entry.Time.After(use.LastSeen) {
			use.LastSeen = entry.Time.Time
		}
		if len(use.Objects) < maxObjects {
			use.Objects = append(use.Objects, ref)
		}
	}
	if applied := lastAppliedVersion(object.Annotations[lastAppliedAnnotation]); applied != "" {
		if version, ok := scan.versions[applied]; ok {
			use := useOf(uses, "la|"+applied+"|"+version.GVK.Kind, WriterUse{Version: version, LastApplied: true})
			use.Count++
			if len(use.Objects) < maxObjects {
				use.Objects = append(use.Objects, ref)
			}
		}
	}
}

func useOf(uses map[string]*WriterUse, key string, initial WriterUse) *WriterUse {
	use := uses[key]
	if use == nil {
		use = &initial
		uses[key] = use
	}
	return use
}

// movedOn: the same manager wrote the object later through another version
// (same operation and subresource), so entry is history.
func movedOn(entries []metav1.ManagedFieldsEntry, entry *metav1.ManagedFieldsEntry) bool {
	for i := range entries {
		other := &entries[i]
		if other == entry || other.Manager != entry.Manager || other.Operation != entry.Operation ||
			other.Subresource != entry.Subresource || other.APIVersion == entry.APIVersion {
			continue
		}
		if entry.Time == nil || (other.Time != nil && other.Time.After(entry.Time.Time)) {
			return true
		}
	}
	return false
}

// isControlPlaneManager: the API server, controller manager, scheduler and
// kubelet, and the API server's priority-and-fairness bootstrap.
func isControlPlaneManager(manager string) bool {
	switch manager {
	case "kube-apiserver", "kube-controller-manager", "kube-scheduler", "kubelet":
		return true
	}
	return strings.HasPrefix(manager, "api-priority-and-fairness-")
}

// lastAppliedVersion reads apiVersion from kubectl's last-applied annotation.
func lastAppliedVersion(annotation string) string {
	if annotation == "" {
		return ""
	}
	var head struct {
		APIVersion string `json:"apiVersion"`
	}
	if err := json.Unmarshal([]byte(annotation), &head); err != nil {
		return ""
	}
	return head.APIVersion
}

// writerList orders uses: by removal, then version, then manager.
func writerList(uses map[string]*WriterUse) []WriterUse {
	out := make([]WriterUse, 0, len(uses))
	for _, use := range uses {
		out = append(out, *use)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Version.Removed != b.Version.Removed {
			return a.Version.Removed.Less(b.Version.Removed)
		}
		if a.Version.GVK != b.Version.GVK {
			return a.Version.GVK.String() < b.Version.GVK.String()
		}
		if a.LastApplied != b.LastApplied {
			return !a.LastApplied
		}
		return a.Manager+a.Operation < b.Manager+b.Operation
	})
	return out
}

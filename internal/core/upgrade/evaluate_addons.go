// evaluate_addons.go: deprecated versions of custom resources. A Kubernetes
// upgrade does not remove them — the add-on that installed the CRD does, in an
// update of its own — so they are Info, in a group of their own, each with who
// installed the CRD and what was seen of the version's use (apiUse: requests
// by verb, writers through it, releases declaring it). A version the CRD no
// longer serves but still lists as stored is said too: the add-on's update
// that drops it needs the stored objects migrated first. A CRD the provider
// keeps is the provider's to move along, updated with the cluster: only a
// version something was seen using is said, the rest counted.
package upgrade

import (
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
)

// addonAPIs adds the findings of every CRD the collector kept, and of
// deprecated versions of other groups the API server counted requests to that
// no CRD here explains (the CRDs could not be read, or an aggregated API).
func (e *evaluation) addonAPIs(uses map[schema.GroupVersionKind]*apiUse) {
	metricRead := e.facts.RequestsCoverage.State == CoverageChecked
	explained := map[schema.GroupVersionKind]bool{}
	for i := range e.facts.CRDs {
		e.crdAPIs(&e.facts.CRDs[i], uses, explained, metricRead)
	}
	for _, use := range sortedUses(uses) {
		if !use.requested || !use.removedIn.IsZero() || explained[use.gvk] || builtinGroup(use.gvk.Group) {
			continue
		}
		finding := Finding{
			Check: CheckAddonAPIs, Severity: SeverityInfo,
			Title:    use.name() + " is deprecated and still used",
			Detail:   "The API server counts requests to this deprecated version. A Kubernetes upgrade does not remove it.",
			Evidence: use.evidence(), Signal: use.signal(), LastSeen: use.lastSeen(),
			Action: use.action("a version that is not deprecated"),
		}
		if e.facts.CRDsCoverage.State != CoverageChecked {
			finding.Detail += " The CustomResourceDefinitions could not be read, so who installed it is not known."
		}
		use.addObjects(&finding)
		e.add(finding)
	}
}

// crdAPIs adds one CRD's findings — its deprecated served versions, the
// stored versions it no longer serves — and marks its versions explained. Of
// the provider's, only a version something uses is said; the rest counted.
func (e *evaluation) crdAPIs(crd *CRDFacts, uses map[schema.GroupVersionKind]*apiUse, explained map[schema.GroupVersionKind]bool, metricRead bool) {
	ref := ObjectRef{Kind: "CustomResourceDefinition", ResourceType: resourceKey(apiextensionsGroup, "customresourcedefinitions"), Name: crd.Name}
	for _, version := range crd.Versions {
		gvk := schema.GroupVersionKind{Group: crd.Group, Version: version.Name, Kind: crd.Kind}
		explained[gvk] = true
		if !version.Deprecated || !version.Served {
			continue
		}
		if use := uses[gvk]; crd.Provider && (use == nil || !use.hasEvidence()) {
			e.providerVersions++
			continue
		}
		e.add(addonVersionFinding(crd, version, uses[gvk], ref, metricRead))
	}
	unserved := unservedStoredVersions(crd)
	switch {
	case len(unserved) == 0:
	case crd.Provider:
		e.providerVersions += len(unserved) // the provider migrates its stored objects
	default:
		finding := Finding{
			Check: CheckAddonAPIs, Severity: SeverityInfo,
			Title:   fmt.Sprintf("%s may still store objects as %s", crd.Name, strings.Join(unserved, ", ")),
			Detail:  "status.storedVersions lists versions the CRD no longer serves.",
			Action:  "Migrate the stored objects before an update of the add-on drops those versions.",
			Objects: []ObjectRef{ref},
		}
		if crd.Owner != "" {
			finding.Evidence = []string{"Installed by " + crd.Owner + "."}
		}
		e.add(finding)
	}
}

// addonCoverage is the CRDs' coverage, with how many versions of the
// provider's CRDs were left out.
func (e *evaluation) addonCoverage() Coverage {
	coverage := withCheck(e.facts.CRDsCoverage, CheckAddonAPIs)
	if n := e.providerVersions; n > 0 {
		seen := fmt.Sprintf("nothing seen using %s", plural(n, "it", "them"))
		if e.facts.RequestsCoverage.State != CoverageChecked {
			seen = fmt.Sprintf("no write through %s seen (requests could not be read)", plural(n, "it", "them"))
		}
		note := fmt.Sprintf("Left out: %d %s of CRDs the provider keeps and updates itself, with %s.", n, plural(n, "version", "versions"), seen)
		coverage.Note = strings.TrimSpace(coverage.Note + " " + note)
	}
	return coverage
}

// builtinGroup: a group Kubernetes itself serves (its deprecations without a
// removal are not findings; those with one are the lifecycle table's).
func builtinGroup(group string) bool { return scheme.Scheme.IsGroupRegistered(group) }

// addonVersionFinding is one deprecated served version of a CRD; use is nil
// when nothing was seen of it. metricRead: the request count was readable,
// so "nothing seen" means nothing, not "could not look".
func addonVersionFinding(crd *CRDFacts, version CRDVersionFacts, use *apiUse, ref ObjectRef, metricRead bool) Finding {
	name := fmt.Sprintf("%s %s/%s", crd.Kind, crd.Group, version.Name)
	removal := " A Kubernetes upgrade does not remove it; an update of the add-on may."
	timing := TimingNone
	if crd.Provider {
		// The upgrade's own risk: due before it, and not in the add-ons' group.
		removal = " The provider keeps this CRD and updates it with the cluster: an upgrade may remove this version."
		timing = TimingBeforeControlPlane
	}
	finding := Finding{
		Check: CheckAddonAPIs, Severity: SeverityInfo, Timing: timing,
		Title:   name + " is deprecated",
		Detail:  firstNonEmpty(version.Warning, "The CRD marks this version deprecated.") + removal,
		Objects: []ObjectRef{ref},
	}
	if crd.Owner != "" {
		finding.Evidence = append(finding.Evidence, "Installed by "+crd.Owner+".")
	}
	target := firstNonEmpty(storageVersion(crd), "a version that is not deprecated")
	if use == nil || !use.hasEvidence() {
		if metricRead {
			finding.Evidence = append(finding.Evidence, "No request or write through this version was seen since the API server started.")
			finding.Action = "Nothing to move now. Check the add-on's release notes before updating it."
		} else {
			finding.Evidence = append(finding.Evidence, "Requests to it could not be read (see What was checked), and no write through it was found.")
			finding.Action = "Look for its clients in the API server's audit log, and check the add-on's release notes before updating it."
		}
		return finding
	}
	finding.Title += " and still used"
	finding.Evidence = append(finding.Evidence, use.evidence()...)
	finding.Signal, finding.LastSeen = use.signal(), use.lastSeen()
	finding.Action = use.action(fmt.Sprintf("%s %s/%s", crd.Kind, crd.Group, target))
	switch {
	case crd.Provider:
		finding.Action += " Do it before the upgrade: the provider decides when this version goes."
	case crd.Owner != "":
		finding.Action += " The add-on decides when this version goes: check its release notes before updating it."
	}
	use.addObjects(&finding)
	return finding
}

// storageVersion is the version a CRD stores its objects as.
func storageVersion(crd *CRDFacts) string {
	for _, version := range crd.Versions {
		if version.Storage {
			return version.Name
		}
	}
	return ""
}

// unservedStoredVersions lists, sorted, the stored versions a CRD does not serve.
func unservedStoredVersions(crd *CRDFacts) []string {
	served := map[string]bool{}
	for _, version := range crd.Versions {
		served[version.Name] = version.Served
	}
	var unserved []string
	for _, stored := range crd.StoredVersions {
		if !served[stored] {
			unserved = append(unserved, stored)
		}
	}
	sort.Strings(unserved)
	return unserved
}

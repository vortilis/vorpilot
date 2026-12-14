// evaluate_unserved.go: admission webhooks, aggregated APIs and CRD
// conversions nothing serves — their Service does not exist, or selects no
// pods (collect_backends.go). They are broken now, whatever the target, and
// are usually left behind by something removed: one finding per namespace of
// their Services, with the objects to delete or to restore what served them.
// A webhook that is skipped, or whose rules match nothing the cluster serves,
// breaks nothing: beside something broken it goes into the same finding, on
// its own it is only counted.
package upgrade

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	validatingWebhookGVK = schema.GroupVersionKind{Group: "admissionregistration.k8s.io", Version: "v1", Kind: "ValidatingWebhookConfiguration"}
	mutatingWebhookGVK   = schema.GroupVersionKind{Group: "admissionregistration.k8s.io", Version: "v1", Kind: "MutatingWebhookConfiguration"}
	crdGVK               = schema.GroupVersionKind{Group: apiextensionsGroup, Version: "v1", Kind: "CustomResourceDefinition"}
	apiServiceGVK        = schema.GroupVersionKind{Group: "apiregistration.k8s.io", Version: "v1", Kind: "APIService"}
)

// unserved judges what nothing serves, by the namespace of its Services; how
// many webhook configurations nothing serves break nothing (and are in no
// finding).
func (e *evaluation) unserved() int {
	byNamespace := map[string][]BackendFacts{}
	for _, backend := range e.facts.Unserved {
		namespace, _, _ := strings.Cut(backend.Service, "/")
		byNamespace[namespace] = append(byNamespace[namespace], backend)
	}
	namespaces := make([]string, 0, len(byNamespace))
	for namespace := range byNamespace {
		namespaces = append(namespaces, namespace)
	}
	sort.Strings(namespaces)
	harmless := harmlessCount{listed: map[string]bool{}, harmless: map[string]bool{}}
	for _, namespace := range namespaces {
		backends := byNamespace[namespace]
		broken := slices.ContainsFunc(backends, brokenNow)
		if broken {
			e.add(e.unservedFinding(namespace, backends))
		}
		harmless.add(backends, broken)
	}
	return harmless.count()
}

// harmlessCount counts the webhook configurations nothing serves that break
// nothing, leaving out those a finding lists already.
type harmlessCount struct {
	listed, harmless map[string]bool
	unlisted         int
}

func (h *harmlessCount) add(backends []BackendFacts, broken bool) {
	for _, backend := range backends {
		for _, name := range backend.Names {
			key := string(backend.Kind) + "/" + name
			if broken {
				h.listed[key] = true
			} else {
				h.harmless[key] = true
			}
		}
		if !broken {
			h.unlisted += backend.MoreNames
		}
	}
}

func (h *harmlessCount) count() int {
	count := h.unlisted
	for key := range h.harmless {
		if !h.listed[key] {
			count++
		}
	}
	return count
}

// brokenNow: nothing serving it breaks something now — an API, a conversion,
// a webhook that fails closed on something the cluster serves.
func brokenNow(backend BackendFacts) bool {
	switch backend.Kind {
	case BackendAPIService, BackendConversion:
		return true
	}
	return backend.FailClosed && len(backend.Covers)+backend.MoreCovered > 0
}

// unservedTally counts the distinct objects of one finding by what they are.
type unservedTally struct {
	hooks, conversions, apis int
}

func (t *unservedTally) count(kind BackendKind, n int) {
	switch kind {
	case BackendAPIService:
		t.apis += n
	case BackendConversion:
		t.conversions += n
	default:
		t.hooks += n
	}
}

// unservedFinding is the finding for the backends of one namespace's
// Services: which Services are gone or empty, what is broken now, what to do.
func (e *evaluation) unservedFinding(namespace string, backends []BackendFacts) Finding {
	finding := Finding{Check: CheckUnservedBackends, Severity: SeverityWarning, Timing: TimingBeforeControlPlane}
	var tally unservedTally
	seen := map[ObjectRef]bool{}
	var gone, empty, covers []string
	moreCovers := 0
	for _, backend := range backends {
		kind, gvk := objectOf(backend.Kind)
		for _, name := range backend.Names {
			ref := ObjectRef{Kind: kind, ResourceType: e.facts.Served.ResourceType(gvk), Name: name}
			if !seen[ref] {
				seen[ref] = true
				finding.addObject(ref)
				tally.count(backend.Kind, 1)
			}
		}
		finding.MoreObjects += backend.MoreNames
		tally.count(backend.Kind, backend.MoreNames)
		if backend.Missing == MissingService {
			gone = appendNew(gone, backend.Service)
		} else {
			empty = appendNew(empty, backend.Service)
		}
		if backend.FailClosed {
			for _, covered := range backend.Covers {
				covers = appendNew(covers, covered)
			}
			moreCovers += backend.MoreCovered
		}
		finding.Evidence = append(finding.Evidence, unservedEvidence(backend))
	}
	finding.Title = fmt.Sprintf("Nothing in %s serves %s", namespace, tally.text())
	finding.Detail = unservedDetail(gone, empty, listText(covers, moreCovers), tally)
	finding.Action = unservedAction(tally)
	return finding
}

// objectOf is the kind of object a backend's names are.
func objectOf(kind BackendKind) (string, schema.GroupVersionKind) {
	switch kind {
	case BackendMutating:
		return mutatingWebhookGVK.Kind, mutatingWebhookGVK
	case BackendAPIService:
		return apiServiceGVK.Kind, apiServiceGVK
	case BackendConversion:
		return crdGVK.Kind, crdGVK
	}
	return validatingWebhookGVK.Kind, validatingWebhookGVK
}

func appendNew(items []string, item string) []string {
	if slices.Contains(items, item) {
		return items
	}
	return append(items, item)
}

// text counts what a finding names: "2 webhook configurations and 9 CRD
// conversions".
func (t unservedTally) text() string {
	var parts []string
	if t.hooks > 0 {
		parts = append(parts, fmt.Sprintf("%d webhook %s", t.hooks, plural(t.hooks, "configuration", "configurations")))
	}
	if t.apis > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", t.apis, plural(t.apis, "API", "APIs")))
	}
	if t.conversions > 0 {
		parts = append(parts, fmt.Sprintf("%d CRD %s", t.conversions, plural(t.conversions, "conversion", "conversions")))
	}
	return joinList(parts)
}

// unservedDetail says which Services are gone or select no pods, and what is
// broken now.
func unservedDetail(gone, empty []string, covers string, tally unservedTally) string {
	var sentences []string
	if len(gone) > 0 {
		sentences = append(sentences, fmt.Sprintf("The %s %s %s.", plural(len(gone), "Service", "Services"), listText(gone, 0),
			plural(len(gone), "does not exist", "do not exist")))
	}
	if len(empty) > 0 {
		sentences = append(sentences, fmt.Sprintf("No pods run behind the %s %s.", plural(len(empty), "Service", "Services"), listText(empty, 0)))
	}
	if covers != "" {
		sentences = append(sentences, fmt.Sprintf("Changes to %s fail now: the webhooks that cover them fail closed.", covers))
	}
	if tally.apis > 0 {
		sentences = append(sentences, "API discovery is incomplete and namespaces cannot be deleted now.")
	}
	if tally.conversions > 0 {
		sentences = append(sentences, "Objects of the converted CRDs cannot be read or written in other versions now.")
	}
	return strings.Join(sentences, " ")
}

// unservedAction: delete what is left behind — a CRD only when its objects
// may go with it — or restore what served it.
func unservedAction(tally unservedTally) string {
	var remove []string
	if tally.hooks > 0 {
		remove = append(remove, "the webhook "+plural(tally.hooks, "configuration", "configurations"))
	}
	if tally.apis > 0 {
		remove = append(remove, "the "+plural(tally.apis, "APIService", "APIServices"))
	}
	crds := "the CRDs whose objects are no longer needed: deleting a CRD deletes its objects."
	if tally.conversions == 1 {
		crds = "the CRD if its objects are no longer needed: deleting a CRD deletes its objects."
	}
	action := "If what served them was removed, delete "
	switch {
	case len(remove) > 0 && tally.conversions > 0:
		action += joinList(remove) + ", and " + crds
	case len(remove) > 0:
		action += joinList(remove) + "."
	default:
		action += crds
	}
	return action + " If it should still run, restore it."
}

// unservedEvidence is one backend: what calls the Service and what it covers.
func unservedEvidence(backend BackendFacts) string {
	names := listText(backend.Names, backend.MoreNames)
	many := len(backend.Names)+backend.MoreNames > 1
	switch backend.Kind {
	case BackendAPIService:
		if many {
			return fmt.Sprintf("The APIs %s are served through %s.", names, backend.Service)
		}
		return fmt.Sprintf("The API %s is served through %s.", names, backend.Service)
	case BackendConversion:
		if many {
			return fmt.Sprintf("The CRDs %s convert their versions through %s.", names, backend.Service)
		}
		return fmt.Sprintf("The CRD %s converts its versions through %s.", names, backend.Service)
	}
	hooks := "Validating webhooks of " + names
	if backend.Kind == BackendMutating {
		hooks = "Mutating webhooks of " + names
	}
	covers := listText(backend.Covers, backend.MoreCovered)
	switch {
	case covers == "":
		return fmt.Sprintf("%s call %s and cover nothing the cluster serves.", hooks, backend.Service)
	case backend.FailClosed:
		return fmt.Sprintf("%s call %s and fail closed on %s.", hooks, backend.Service, covers)
	}
	return fmt.Sprintf("%s call %s and are skipped (%s).", hooks, backend.Service, covers)
}

// unservedCoverage is the backends' coverage, partial when not every CRD was
// read (their conversions may be missing), with how many webhooks nothing
// serves break nothing and how many objects are served from outside the
// cluster.
func (e *evaluation) unservedCoverage(harmless int) Coverage {
	ran := e.facts.BackendsCoverage.State != ""
	coverage := withCheck(e.facts.BackendsCoverage, CheckUnservedBackends)
	var notes []string
	if coverage.Note != "" {
		notes = append(notes, coverage.Note)
	}
	if ran && e.facts.CRDsCoverage.State != CoverageChecked {
		coverage.State = partialOfChecked(coverage.State)
		notes = append(notes, "Not every CRD was read: conversion webhooks may be missing.")
	}
	if harmless > 0 {
		notes = append(notes, fmt.Sprintf("%d webhook %s nothing serves %s nothing: skipped when unreachable, or covering nothing the cluster serves.",
			harmless, plural(harmless, "configuration", "configurations"), plural(harmless, "breaks", "break")))
	}
	if n := e.facts.OutsideBackends; n > 0 {
		notes = append(notes, fmt.Sprintf("%d %s served from outside the cluster, not followed.",
			n, plural(n, "webhook configuration, API or conversion is", "webhook configurations, APIs or conversions are")))
	}
	coverage.Note = strings.Join(notes, " ")
	return coverage
}

// partialOfChecked: a checked state becomes partial; any other stays.
func partialOfChecked(state CoverageState) CoverageState {
	if state == CoverageChecked {
		return CoveragePartial
	}
	return state
}

// listText names up to three and counts the rest, more of them unlisted.
func listText(items []string, more int) string {
	if len(items) <= 3 && more == 0 {
		return joinList(items)
	}
	shown := items[:min(len(items), 3)]
	return fmt.Sprintf("%s and %d more", strings.Join(shown, ", "), len(items)-len(shown)+more)
}

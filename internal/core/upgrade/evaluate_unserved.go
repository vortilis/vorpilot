// evaluate_unserved.go: admission webhooks, aggregated APIs and CRD
// conversions nothing serves — their Service does not exist, selects no pods,
// has no pod ready, or the API server's calls to it fail
// (collect_backends.go). They are broken now, whatever the target: one
// finding per namespace of their Services. Its action names no cause the
// check does not know: what is gone was usually left behind by something
// removed (delete it, or restore what served it); what runs but does not
// serve is to be fixed, the evidence saying what the API server sees, or
// deleted. An API the cloud provider manages is never advised for deletion.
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

// unservedServices are a finding's Services by why nothing serves them.
type unservedServices struct {
	gone, empty, notReady, failing []string
}

func (s *unservedServices) add(backend BackendFacts) {
	switch backend.Missing {
	case MissingService:
		s.gone = appendNew(s.gone, backend.Service)
	case MissingPods:
		s.empty = appendNew(s.empty, backend.Service)
	case MissingReady:
		s.notReady = appendNew(s.notReady, backend.Service)
	default:
		s.failing = appendNew(s.failing, backend.Service)
	}
}

// unservedFinding is the finding for the backends of one namespace's
// Services: which Services are gone, empty, not ready or failing, what is
// broken now, what to do.
func (e *evaluation) unservedFinding(namespace string, backends []BackendFacts) Finding {
	finding := Finding{Check: CheckUnservedBackends, Severity: SeverityWarning, Timing: TimingBeforeControlPlane}
	// tally counts every object; removable leaves out the provider's APIs,
	// which no advice deletes.
	var tally, removable unservedTally
	var causes actionCauses
	provider := 0
	seen := map[ObjectRef]bool{}
	var services unservedServices
	var covers []string
	moreCovers := 0
	for _, backend := range backends {
		kind, gvk := objectOf(backend.Kind)
		added := 0
		for _, name := range backend.Names {
			ref := ObjectRef{Kind: kind, ResourceType: e.facts.Served.ResourceType(gvk), Name: name}
			if !seen[ref] {
				seen[ref] = true
				finding.addObject(ref)
				added++
			}
		}
		finding.MoreObjects += backend.MoreNames
		tally.count(backend.Kind, added+backend.MoreNames)
		if backend.Provider {
			provider += added + backend.MoreNames
		} else {
			removable.count(backend.Kind, added+backend.MoreNames)
			causes.add(backend)
		}
		services.add(backend)
		if backend.FailClosed {
			for _, covered := range backend.Covers {
				covers = appendNew(covers, covered)
			}
			moreCovers += backend.MoreCovered
		}
		finding.Evidence = append(finding.Evidence, unservedEvidence(backend))
	}
	finding.Title = fmt.Sprintf("Nothing in %s serves %s", namespace, tally.text())
	finding.Detail = unservedDetail(services, listText(covers, moreCovers), tally)
	finding.Action = unservedAction(removable, causes, provider)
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

// unservedDetail says which Services are gone, select no pods, have no pod
// ready or fail the API server's calls, and what is broken now.
func unservedDetail(services unservedServices, covers string, tally unservedTally) string {
	var sentences []string
	if gone := services.gone; len(gone) > 0 {
		sentences = append(sentences, fmt.Sprintf("The %s %s %s.", plural(len(gone), "Service", "Services"), listText(gone, 0),
			plural(len(gone), "does not exist", "do not exist")))
	}
	if empty := services.empty; len(empty) > 0 {
		sentences = append(sentences, fmt.Sprintf("No pods run behind the %s %s.", plural(len(empty), "Service", "Services"), listText(empty, 0)))
	}
	if notReady := services.notReady; len(notReady) > 0 {
		sentences = append(sentences, fmt.Sprintf("No pod behind the %s %s is ready.", plural(len(notReady), "Service", "Services"),
			listText(notReady, 0)))
	}
	if failing := services.failing; len(failing) > 0 {
		sentences = append(sentences, fmt.Sprintf("Calls from the API server to the %s %s fail.", plural(len(failing), "Service", "Services"),
			listText(failing, 0)))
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

// actionCauses are what the action of a finding must answer, of the backends
// it may advise deleting: a Service gone or empty (restore), one that runs
// but does not serve (fix), and whether the API server said why (an
// unavailable API's reason, a call that cannot be made).
type actionCauses struct {
	gone, fix, said bool
}

func (c *actionCauses) add(backend BackendFacts) {
	switch backend.Missing {
	case MissingService, MissingPods:
		c.gone = true
	default:
		c.fix = true
	}
	c.said = c.said || len(backend.Unavailable) > 0 || backend.Unreachable != ""
}

// unservedAction names no cause the check does not know: what is gone was
// left behind (delete it, or restore what served it), what runs but does not
// serve is to be fixed or what calls it deleted, both together say both; the
// evidence is pointed to only when it holds the API server's word. removable
// leaves out the provider's APIs: provider counts them, and they are its to
// check, never advised for deletion.
func unservedAction(removable unservedTally, causes actionCauses, provider int) string {
	var parts []string
	if removable.hooks+removable.apis+removable.conversions > 0 {
		said := ""
		if causes.said {
			said = ": the evidence says what the API server sees"
		}
		switch {
		case causes.fix && causes.gone:
			parts = append(parts, "Restore or fix what serves them"+said+". Otherwise delete "+deleteText(removable))
		case causes.fix:
			parts = append(parts, "Fix what serves them"+said+". Otherwise delete "+deleteText(removable))
		default:
			parts = append(parts, "If what served them was removed, delete "+deleteText(removable)+" If it should still run, restore it.")
		}
	}
	if provider > 0 {
		parts = append(parts, fmt.Sprintf("The cloud provider manages %s: check the add-on's state.", plural(provider, "the API", "the APIs")))
	}
	return strings.Join(parts, " ")
}

// deleteText is what to delete, as a sentence's end: a CRD only when its
// objects may go with it.
func deleteText(tally unservedTally) string {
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
	switch {
	case len(remove) > 0 && tally.conversions > 0:
		return joinList(remove) + ", and " + crds
	case len(remove) > 0:
		return joinList(remove) + "."
	}
	return crds
}

// unavailableWords are the reasons of an APIService's Available condition in
// words (the API server's in kube-aggregator); another is shown as it is.
var unavailableWords = map[string]string{
	"ServiceNotFound":      "its Service does not exist",
	"ServiceAccessError":   "it cannot read its Service",
	"ServicePortError":     "its Service has no such port",
	"EndpointsNotFound":    "its Service has no endpoints",
	"EndpointsAccessError": "it cannot read the Service's endpoints",
	"MissingEndpoints":     "no ready pod is behind its Service",
	"FailedDiscoveryCheck": "its discovery request failed",
}

// unavailableText is why the API server reports an API unavailable.
func unavailableText(api UnavailableAPI) string {
	if words, known := unavailableWords[api.Reason]; known {
		return words
	}
	switch {
	case api.Reason != "" && api.Message != "":
		return api.Reason + ": " + api.Message
	case api.Reason != "":
		return api.Reason
	case api.Message != "":
		return api.Message
	}
	return "unavailable"
}

// unservedEvidence is one backend: what calls the Service, what it covers, and
// why the API server's calls fail.
func unservedEvidence(backend BackendFacts) string {
	evidence := backendEvidence(backend)
	if backend.Unreachable != "" {
		evidence += " The API server cannot call it: " + backend.Unreachable + "."
	}
	return evidence
}

// apisEvidence is the APIServices the API server reports unavailable, with
// why: up to three named, the rest counted.
func apisEvidence(backend BackendFacts) string {
	apis := backend.Unavailable
	if len(apis) == 1 && backend.MoreUnavailable == 0 {
		return fmt.Sprintf("The API %s is served through %s; the API server reports: %s.", apis[0].Name, backend.Service, unavailableText(apis[0]))
	}
	shown := make([]string, 0, 3)
	for _, api := range apis[:min(len(apis), 3)] {
		shown = append(shown, api.Name+" ("+unavailableText(api)+")")
	}
	names := joinList(shown)
	if more := len(apis) - len(shown) + backend.MoreUnavailable; more > 0 {
		names = fmt.Sprintf("%s and %d more", strings.Join(shown, ", "), more)
	}
	return fmt.Sprintf("The APIs %s are served through %s; the API server reports them unavailable.", names, backend.Service)
}

// backendEvidence is what calls the backend's Service and what it covers.
func backendEvidence(backend BackendFacts) string {
	names := listText(backend.Names, backend.MoreNames)
	many := len(backend.Names)+backend.MoreNames > 1
	switch backend.Kind {
	case BackendAPIService:
		if len(backend.Unavailable) > 0 {
			return apisEvidence(backend)
		}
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

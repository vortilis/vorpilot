// evaluate_apiuse.go: one finding per API version in use. Every trace of a
// kind at a version — the API server's request count and the verbs it saw,
// the managers that wrote through it, kubectl's last-applied configuration,
// the Helm releases whose manifests declare it — is gathered into one apiUse,
// so a finding says who uses a version and how, and the action names them.
//
// Built-in versions the path removes (the lifecycle table) are judged here; a
// removed version is only a finding where something still uses it, and the
// severity follows the evidence:
//   - requests (metric) or a Helm release's current manifest — a live client,
//     or `helm upgrade` building the current objects from that manifest:
//     Blocker on the removal's step;
//   - a manager's last write or last-applied only — a client that may still
//     use it: Warning;
//   - a removal past the newest target: Info.
//
// Deprecated versions of custom resources are the add-on's (evaluate_addons.go).
package upgrade

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// apiUse is everything seen of one kind at one version.
type apiUse struct {
	gvk      schema.GroupVersionKind
	resource string
	// requested: the API server counted requests to it; removedIn is the
	// removal its label gave.
	requested bool
	removedIn Minor
	// verbs by subresource ("" for the resource itself), each by verb.
	verbs       map[string]map[string]int64
	writers     []WriterUse
	lastApplied *WriterUse
	releases    []string
	helmObjects []ObjectRef
	helmMore    int // the releases' objects past those listed
}

// hasEvidence: anything at all was seen.
func (u *apiUse) hasEvidence() bool {
	return u.requested || len(u.writers) > 0 || u.lastApplied != nil || len(u.releases) > 0
}

// apiUses gathers the traces of every kind at every version.
func (e *evaluation) apiUses() map[schema.GroupVersionKind]*apiUse {
	kinds := map[schema.GroupVersionResource]string{}
	for gvk, resource := range e.facts.Served.resources {
		kinds[gvk.GroupVersion().WithResource(resource.name)] = gvk.Kind
	}
	uses := map[schema.GroupVersionKind]*apiUse{}
	useOf := func(gvk schema.GroupVersionKind, resource string) *apiUse {
		use := uses[gvk]
		if use == nil {
			use = &apiUse{gvk: gvk, resource: resource, verbs: map[string]map[string]int64{}}
			uses[gvk] = use
		}
		return use
	}
	for _, request := range e.facts.Requests {
		gvr := schema.GroupVersionResource{Group: request.Group, Version: request.Version, Resource: request.Resource}
		use := useOf(gvr.GroupVersion().WithKind(kinds[gvr]), request.Resource)
		use.requested = true
		if !request.RemovedIn.IsZero() {
			use.removedIn = request.RemovedIn
		}
		for verb, count := range request.Verbs {
			if use.verbs[request.Subresource] == nil {
				use.verbs[request.Subresource] = map[string]int64{}
			}
			use.verbs[request.Subresource][verb] += count
		}
	}
	for _, writer := range e.facts.Writers {
		use := useOf(writer.Version.GVK, e.facts.Served.resources[writer.Version.GVK].name)
		if writer.LastApplied {
			copied := writer
			use.lastApplied = &copied
		} else {
			use.writers = append(use.writers, writer)
		}
	}
	for i := range e.facts.Helm {
		e.addHelmUses(&e.facts.Helm[i], useOf)
	}
	return uses
}

// addHelmUses records the served kinds a release's manifest declares.
func (e *evaluation) addHelmUses(release *HelmReleaseFacts, useOf func(schema.GroupVersionKind, string) *apiUse) {
	for _, kind := range release.Kinds {
		if !e.facts.Served.Serves(kind.GVK) {
			continue // gone already: helmGone's
		}
		use := useOf(kind.GVK, e.facts.Served.resources[kind.GVK].name)
		use.releases = append(use.releases, fmt.Sprintf("%s/%s (revision %d)", release.Namespace, release.Name, release.Revision))
		for _, object := range kind.Objects {
			use.helmObjects = append(use.helmObjects, ObjectRef{
				Kind: kind.GVK.Kind, ResourceType: e.facts.Served.ResourceType(kind.GVK), Namespace: object.Namespace, Name: object.Name,
			})
		}
		use.helmMore += kind.More
	}
}

// removedAPIs adds a finding per built-in version the path removes, or that
// is deprecated with a later removal, that something still uses.
func (e *evaluation) removedAPIs(uses map[schema.GroupVersionKind]*apiUse) {
	for _, use := range sortedUses(uses) {
		removed := use.removedIn
		replacement := schema.GroupVersionKind{}
		if entry, ok := e.table.lookup(use.gvk); ok {
			removed, replacement = entry.Removed, entry.Replacement
		}
		if removed.IsZero() || !use.hasEvidence() || !e.current.Less(removed) {
			continue // no removal to judge (or an add-on's), nothing seen, or gone already
		}
		e.add(e.removedAPIFinding(use, removed, replacement))
	}
}

func (e *evaluation) removedAPIFinding(use *apiUse, removed Minor, replacement schema.GroupVersionKind) Finding {
	finding := Finding{
		Check: CheckRemovedAPIs, Title: fmt.Sprintf("%s is removed in %s", use.name(), removed),
		Evidence: use.evidence(), Signal: use.signal(), LastSeen: use.lastSeen(),
	}
	finding.Action = use.action(replacementTarget(replacement))
	step, onPath := e.stepOf(removed)
	switch {
	case !onPath:
		finding.Severity = SeverityInfo
		finding.Detail = fmt.Sprintf("It is deprecated; %s removes it.", removed)
	case use.requested || len(use.releases) > 0:
		finding.Severity, finding.Step, finding.Timing = SeverityBlocker, step.To, TimingBeforeControlPlane
		finding.Detail = use.breakage(removed)
	default:
		finding.Severity, finding.Step, finding.Timing = SeverityWarning, step.To, TimingBeforeControlPlane
		finding.Detail = "Objects were last written through it, so their writers may still use it."
	}
	use.addObjects(&finding)
	return finding
}

// name is "FlowSchema flowcontrol.apiserver.k8s.io/v1beta3", or the resource
// when the kind is not known.
func (u *apiUse) name() string {
	if u.gvk.Kind == "" {
		return gvrText(u.gvk.GroupVersion().WithResource(u.resource))
	}
	return fmt.Sprintf("%s %s", u.gvk.Kind, u.gvk.GroupVersion())
}

// breakage says what fails when removed comes.
func (u *apiUse) breakage(removed Minor) string {
	switch {
	case u.requested && len(u.releases) > 0:
		return fmt.Sprintf("Clients still call it and Helm releases declare it: both fail once %s removes it.", removed)
	case u.requested:
		return fmt.Sprintf("Clients still call it: they fail once %s removes it.", removed)
	}
	return fmt.Sprintf("Helm releases declare it: helm upgrade fails once %s removes it.", removed)
}

// replacementTarget is what to move to: the lifecycle's replacement, else a
// newer version of the API.
func replacementTarget(replacement schema.GroupVersionKind) string {
	if replacement.Empty() {
		return "a newer version of the API"
	}
	return fmt.Sprintf("%s %s", replacement.Kind, replacement.GroupVersion())
}

// action names who to move to target: the writers, kubectl's applies, the
// releases; with only requests seen, the audit log is where the client is
// found. When it is due is the finding's timing, not the action's text.
func (u *apiUse) action(target string) string {
	who := u.managers()
	if u.lastApplied != nil {
		who = append(who, "the manifests applied with kubectl")
	}
	if len(u.releases) > 0 {
		who = append(who, "the Helm releases (upgrade their charts or run helm mapkubeapis)")
	}
	if len(who) == 0 {
		return "Find the client in the API server's audit log and move it to " + target + "."
	}
	return "Move " + joinList(who) + " to " + target + "."
}

// managers are the writers' names, once each.
func (u *apiUse) managers() []string {
	seen := map[string]bool{}
	var out []string
	for _, writer := range u.writers {
		if !seen[writer.Manager] {
			seen[writer.Manager] = true
			out = append(out, writer.Manager)
		}
	}
	return out
}

// evidence is what was seen, one sentence each.
func (u *apiUse) evidence() []string {
	var lines []string
	if u.requested {
		lines = append(lines, u.requestsLine())
	}
	for _, writer := range u.writers {
		lines = append(lines, writerLine(writer))
	}
	if u.lastApplied != nil {
		lines = append(lines, fmt.Sprintf("Applied with kubectl as %s: %d %s.", u.gvk.GroupVersion(),
			u.lastApplied.Count, plural(u.lastApplied.Count, "object", "objects")))
	}
	if len(u.releases) > 0 {
		lines = append(lines, fmt.Sprintf("Declared in the manifests of Helm %s %s.",
			plural(len(u.releases), "release", "releases"), joinList(capList(u.releases, 5))))
	}
	if u.readsOnly() {
		lines = append(lines, "Only reads were seen, so the client is likely a controller or a watch. "+
			"The API server's audit log names it: its requests to this version carry the annotation k8s.io/deprecated.")
	}
	return lines
}

// readsOnly: requests were seen with their verbs, all of them reads, and
// nothing wrote. Unknown verbs say nothing either way.
func (u *apiUse) readsOnly() bool {
	if !u.requested || len(u.verbs) == 0 || len(u.writers) > 0 || u.lastApplied != nil || len(u.releases) > 0 {
		return false
	}
	for _, verbs := range u.verbs {
		for verb := range verbs {
			if !readVerbs[verb] {
				return false
			}
		}
	}
	return true
}

var readVerbs = map[string]bool{"GET": true, "LIST": true, "WATCH": true}

// requestsLine is "Requests since the API server started: WATCH 1204, LIST 12, PATCH 3 (status)."
func (u *apiUse) requestsLine() string {
	type count struct {
		label string
		n     int64
	}
	var counts []count
	for subresource, verbs := range u.verbs {
		for verb, n := range verbs {
			label := verb
			if subresource != "" {
				label += " (" + subresource + ")"
			}
			counts = append(counts, count{label, n})
		}
	}
	if len(counts) == 0 {
		return "Requested since the API server started."
	}
	sort.Slice(counts, func(i, j int) bool {
		if counts[i].n != counts[j].n {
			return counts[i].n > counts[j].n
		}
		return counts[i].label < counts[j].label
	})
	parts := make([]string, len(counts))
	for i, c := range counts {
		parts[i] = fmt.Sprintf("%s %d", c.label, c.n)
	}
	return "Requests since the API server started: " + strings.Join(parts, ", ") + "."
}

// writerLine is "Written by flux (Apply), last on 2026-11-01 10:00 UTC, 3 objects."
func writerLine(writer WriterUse) string {
	what := "Written"
	if writer.Subresource != "" {
		what = strings.ToUpper(writer.Subresource[:1]) + writer.Subresource[1:] + " written"
	}
	line := fmt.Sprintf("%s by %s (%s)", what, writer.Manager, writer.Operation)
	if !writer.LastSeen.IsZero() {
		line += ", last on " + writer.LastSeen.UTC().Format("2006-01-02 15:04 MST")
	}
	return fmt.Sprintf("%s, %d %s.", line, writer.Count, plural(writer.Count, "object", "objects"))
}

// signal is the strongest evidence.
func (u *apiUse) signal() Signal {
	switch {
	case u.requested:
		return SignalMetric
	case len(u.releases) > 0:
		return SignalHelm
	case len(u.writers) > 0:
		return SignalManagedFields
	case u.lastApplied != nil:
		return SignalLastApplied
	}
	return SignalNone
}

// lastSeen is the newest write seen.
func (u *apiUse) lastSeen() time.Time {
	var newest time.Time
	for _, writer := range u.writers {
		if writer.LastSeen.After(newest) {
			newest = writer.LastSeen
		}
	}
	return newest
}

// addObjects lists the objects of the evidence on finding, each once: the
// releases', the writers', kubectl's. The unlisted ones are counted as the
// largest single remainder: the sources overlap (a controller writes spec and
// status of the same objects, a release's objects are also its writers'), so a
// sum would count objects twice — this is a floor, never an inflation.
func (u *apiUse) addObjects(finding *Finding) {
	type objectKey struct{ kind, namespace, name string }
	listed := map[objectKey]bool{}
	add := func(ref ObjectRef) {
		key := objectKey{ref.Kind, ref.Namespace, ref.Name}
		if !listed[key] {
			listed[key] = true
			finding.addObject(ref)
		}
	}
	for _, ref := range u.helmObjects {
		add(ref)
	}
	unlisted := u.helmMore
	for _, writer := range append(append([]WriterUse(nil), u.writers...), u.lastAppliedList()...) {
		for _, ref := range writer.Objects {
			add(ref)
		}
		unlisted = max(unlisted, writer.Count-len(writer.Objects))
	}
	finding.MoreObjects += unlisted
}

func (u *apiUse) lastAppliedList() []WriterUse {
	if u.lastApplied == nil {
		return nil
	}
	return []WriterUse{*u.lastApplied}
}

// sortedUses orders uses by group, version and kind, for a stable report.
func sortedUses(uses map[schema.GroupVersionKind]*apiUse) []*apiUse {
	out := make([]*apiUse, 0, len(uses))
	for _, use := range uses {
		out = append(out, use)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].gvk.String()+out[i].resource < out[j].gvk.String()+out[j].resource })
	return out
}

// joinList is "a", "a and b", "a, b and c".
func joinList(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// capList keeps the first n items and says how many more there are.
func capList(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return append(append([]string(nil), items[:n]...), fmt.Sprintf("%d more", len(items)-n))
}

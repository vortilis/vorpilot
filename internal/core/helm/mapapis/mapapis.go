// Package mapapis rewrites a Helm release's records for APIs the cluster no
// longer serves, as helm mapkubeapis does: `helm upgrade` builds the current
// objects from the stored manifest of the revision it starts from and fails on
// a kind the API server does not serve, whatever the new chart says.
//
// Only kinds the cluster no longer serves are mapped. The version an object
// moves to is, in order: the replacement the Kubernetes API types name
// (k8s.io/api's lifecycle, as the upgrade check reads it) when the cluster
// serves it; else a version of the same group that serves the kind, the
// group's preferred first (this covers CRDs, and removals k8s.io/api no
// longer carries, autoscaling/v2beta2 among them). A kind no served version
// has (PodSecurityPolicy, a CRD removed with its operator) cannot have
// objects in the cluster: its documents are removed from the records. A group
// whose discovery failed is never guessed at: the mapping refuses.
//
// The manifest is rewritten in place, document by document: only the
// top-level apiVersion line of a mapped document changes (its quotes, a
// trailing comment, a CR kept), a removed document goes with its "---"
// separator and its "# Source:" comment, and everything else stays byte for
// byte. A document whose top-level apiVersion cannot be found exactly once
// (JSON, flow style, an indented root, a List) refuses the mapping rather
// than risk a wrong record. Hooks' manifests go through the same function:
// an uninstall or a rollback runs them from the records.
package mapapis

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/upgrade"
)

// Served is the cluster's discovery as the mapping needs it. An error says
// the group's discovery failed: nothing is guessed then.
type Served interface {
	// Serves: the cluster serves gvk.
	Serves(gvk schema.GroupVersionKind) (bool, error)
	// VersionsOf are the versions of group that serve kind, the preferred first.
	VersionsOf(group, kind string) ([]string, error)
}

// Mapping is one object whose API moves: To is "" when it is removed.
type Mapping struct {
	Kind, Namespace, Name string
	From, To              string
	// Hook names the hook whose manifest holds it ("" for the release's).
	Hook string
}

// ErrUnmappable marks a manifest that cannot be rewritten safely.
type ErrUnmappable struct{ Reason string }

func (e *ErrUnmappable) Error() string { return e.Reason }

// docHead is what the mapping reads of a document.
type docHead struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Items []struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
	} `json:"items"`
}

// topAPIVersion is a top-level apiVersion line: its value (optionally
// quoted), then spaces, a comment and a CR kept as they are.
var topAPIVersion = regexp.MustCompile(`^apiVersion:(\s*)(["']?)([^"'#\s]+)(["']?)(.*)$`)

// MapManifest rewrites manifest for the kinds the cluster no longer serves
// (package comment); hook names the hook it belongs to, "" for the release's
// own. The mappings come in the manifest's order.
func MapManifest(manifest, hook string, served Served) (string, []Mapping, error) {
	var out strings.Builder
	var mappings []Mapping
	for _, doc := range splitKeeping(manifest) {
		text, mapping, err := mapDocument(doc, served)
		if err != nil {
			return "", nil, err
		}
		if mapping != nil {
			mapping.Hook = hook
			mappings = append(mappings, *mapping)
		}
		out.WriteString(text)
	}
	return out.String(), mappings, nil
}

// HookManifest is one hook of a release: its name and manifest.
type HookManifest struct{ Name, Manifest string }

// MapRelease maps a release's manifest and its hooks' manifests. The hooks
// come back in their order, a hook left with no object as "" (its owner
// drops it); the mappings, the release's first.
func MapRelease(manifest string, hooks []HookManifest, served Served) (string, []string, []Mapping, error) {
	mapped, mappings, err := MapManifest(manifest, "", served)
	if err != nil {
		return "", nil, nil, err
	}
	out := make([]string, len(hooks))
	for i, hook := range hooks {
		text, hookMappings, err := MapManifest(hook.Manifest, hook.Name, served)
		if err != nil {
			return "", nil, nil, err
		}
		if len(hookMappings) > 0 && !hasObject(text) {
			text = ""
		}
		out[i] = text
		mappings = append(mappings, hookMappings...)
	}
	return mapped, out, mappings, nil
}

// hasObject: text holds a document with a kind.
func hasObject(text string) bool {
	for _, doc := range splitKeeping(text) {
		var head docHead
		if yaml.Unmarshal([]byte(doc.body), &head) == nil && head.Kind != "" {
			return true
		}
	}
	return false
}

// document is one document of a manifest with its own "---" line, if any.
type document struct {
	separator string // the "---" line with its newline, "" for the text before the first
	body      string
}

// splitKeeping splits manifest at "---" lines, keeping every byte.
func splitKeeping(manifest string) []document {
	var docs []document
	current := document{}
	for _, line := range strings.SplitAfter(manifest, "\n") {
		if strings.TrimRight(line, " \t\r\n") == "---" {
			docs = append(docs, current)
			current = document{separator: line}
			continue
		}
		current.body += line
	}
	return append(docs, current)
}

// mapDocument rewrites doc when its kind is not served; the mapping is nil
// when nothing changes.
func mapDocument(doc document, served Served) (string, *Mapping, error) {
	whole := doc.separator + doc.body
	var head docHead
	if err := yaml.Unmarshal([]byte(doc.body), &head); err != nil || head.Kind == "" {
		return whole, nil, nil // not an object: comments, an empty document
	}
	gv, err := schema.ParseGroupVersion(head.APIVersion)
	if err != nil {
		return whole, nil, nil
	}
	gvk := gv.WithKind(head.Kind)
	if isList(head) {
		return whole, nil, checkList(head, served)
	}
	ok, err := served.Serves(gvk)
	if err != nil {
		return "", nil, fmt.Errorf("could not check %s: %w", gv, err)
	}
	if ok {
		return whole, nil, nil
	}
	to, err := Replacement(gvk, served)
	if err != nil {
		return "", nil, err
	}
	mapping := &Mapping{Kind: head.Kind, Namespace: head.Metadata.Namespace, Name: head.Metadata.Name, From: head.APIVersion, To: to}
	if to == "" {
		return "", mapping, nil // its API is gone: the object cannot exist
	}
	body, err := rewriteAPIVersion(doc.body, head.APIVersion, to)
	if err != nil {
		return "", nil, err
	}
	return doc.separator + body, mapping, nil
}

// isList: head is a list of objects (helm.IsListKind), which discovery never
// names as a kind: Helm builds its items, so they are what is served or not.
func isList(head docHead) bool { return helm.IsListKind(head.Kind, len(head.Items)) }

// unservedItems lists head's items the cluster does not serve, as
// "group/version Kind".
func unservedItems(head docHead, served Served) ([]string, error) {
	var out []string
	for _, item := range head.Items {
		gv, err := schema.ParseGroupVersion(item.APIVersion)
		if err != nil || item.Kind == "" {
			continue
		}
		ok, err := served.Serves(gv.WithKind(item.Kind))
		if err != nil {
			return nil, fmt.Errorf("could not check %s: %w", gv, err)
		}
		if !ok {
			out = append(out, item.APIVersion+" "+item.Kind)
		}
	}
	return out, nil
}

// checkList refuses a List holding a kind the cluster does not serve: its
// items' apiVersion lines are not top-level, so they are not rewritten.
func checkList(head docHead, served Served) error {
	apis, err := unservedItems(head, served)
	if err != nil {
		return err
	}
	if len(apis) > 0 {
		return &ErrUnmappable{Reason: fmt.Sprintf("a List holds %s, which VorPilot does not rewrite", apis[0])}
	}
	return nil
}

// rewriteAPIVersion replaces the one top-level apiVersion line naming from.
func rewriteAPIVersion(body, from, to string) (string, error) {
	lines := strings.SplitAfter(body, "\n")
	found := -1
	for i, line := range lines {
		match := topAPIVersion.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if match == nil || match[3] != from {
			continue
		}
		if found >= 0 {
			found = -2
			break
		}
		found = i
	}
	if found < 0 {
		return "", &ErrUnmappable{Reason: fmt.Sprintf("the document of %s has no single top-level apiVersion line to rewrite", from)}
	}
	newline := ""
	line := lines[found]
	if strings.HasSuffix(line, "\n") {
		line, newline = strings.TrimSuffix(line, "\n"), "\n"
	}
	match := topAPIVersion.FindStringSubmatch(line)
	lines[found] = "apiVersion:" + match[1] + match[2] + to + match[4] + match[5] + newline
	return strings.Join(lines, ""), nil
}

// Replacement is the version gvk's objects move to, "" when no served version
// has the kind (package comment).
func Replacement(gvk schema.GroupVersionKind, served Served) (string, error) {
	if entry, ok := upgrade.LookupAPIVersion(gvk); ok && !entry.Replacement.Empty() && entry.Replacement.Kind == gvk.Kind {
		ok, err := served.Serves(entry.Replacement)
		if err != nil {
			return "", fmt.Errorf("could not check %s: %w", entry.Replacement.GroupVersion(), err)
		}
		if ok {
			return entry.Replacement.GroupVersion().String(), nil
		}
		// Replaced by a version the cluster no longer serves either: a newer
		// one of the replacement's group may (flowcontrol's v1beta3 → v1).
		if to, err := firstVersion(entry.Replacement.Group, gvk.Kind, served); to != "" || err != nil {
			return to, err
		}
	}
	return firstVersion(gvk.Group, gvk.Kind, served)
}

func firstVersion(group, kind string, served Served) (string, error) {
	versions, err := served.VersionsOf(group, kind)
	if err != nil {
		return "", fmt.Errorf("could not check the versions of %s: %w", groupText(group), err)
	}
	if len(versions) == 0 {
		return "", nil
	}
	return schema.GroupVersion{Group: group, Version: versions[0]}.String(), nil
}

func groupText(group string) string {
	if group == "" {
		return "the core group"
	}
	return group
}

// Unserved lists, once each and sorted, the APIs of manifest the cluster
// no longer serves, as "group/version Kind".
func Unserved(manifest string, served Served) ([]string, error) {
	seen := map[string]bool{}
	for _, doc := range splitKeeping(manifest) {
		var head docHead
		if err := yaml.Unmarshal([]byte(doc.body), &head); err != nil || head.Kind == "" {
			continue
		}
		if isList(head) {
			items, err := unservedItems(head, served)
			if err != nil {
				return nil, err
			}
			for _, api := range items {
				seen[api] = true
			}
			continue
		}
		gv, err := schema.ParseGroupVersion(head.APIVersion)
		if err != nil {
			continue
		}
		ok, err := served.Serves(gv.WithKind(head.Kind))
		if err != nil {
			return nil, fmt.Errorf("could not check %s: %w", gv, err)
		}
		if !ok {
			seen[head.APIVersion+" "+head.Kind] = true
		}
	}
	out := make([]string, 0, len(seen))
	for api := range seen {
		out = append(out, api)
	}
	sort.Strings(out)
	return out, nil
}

// Digest identifies mappings, for the run to find what the plan showed.
func Digest(mappings []Mapping) string {
	sum := sha256.New()
	for _, m := range mappings {
		_, _ = fmt.Fprintf(sum, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\n", m.Hook, m.Kind, m.Namespace, m.Name, m.From, m.To) // a hash never fails
	}
	return "sha256:" + hex.EncodeToString(sum.Sum(nil))
}

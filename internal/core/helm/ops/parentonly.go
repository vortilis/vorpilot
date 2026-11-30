// parentonly.go is the post-renderer of a parent-only upgrade. Helm keeps no
// subchart templates in a release, so rendering the stored chart yields the
// parent's objects only, and a plain upgrade would delete every subchart
// object. This post-renderer appends the previous revision's subchart
// objects and hooks, unchanged.
//
// Helm 4 hands the post-renderer one stream (hooks included) and splits the
// result back into files by the annotation below, which it then removes. Each
// appended document carries its old path (parent/charts/<sub>/templates/...):
// the next revision keeps the same "# Source", the next parent-only upgrade
// recognises the documents as the subchart's again, and the hooks are told
// apart after post-rendering as usual. The annotation never reaches the
// cluster or the record. Checked on a cluster before this was written.
package ops

import (
	"bytes"
	"strings"

	release "helm.sh/helm/v4/pkg/release/v1"
	kyaml "sigs.k8s.io/kustomize/kyaml/yaml"

	"vortilis.com/vorpilot/internal/core/helm"
)

// postRenderFilenameAnnotation is how Helm 4 maps post-rendered documents
// back to their template files.
const postRenderFilenameAnnotation = "postrenderer.helm.sh/postrender-filename"

const sourcePrefix = "# Source: "

// keepSubcharts appends the subchart documents of a previous revision.
type keepSubcharts struct{ docs []string }

// Run implements postrenderer.PostRenderer.
func (k keepSubcharts) Run(rendered *bytes.Buffer) (*bytes.Buffer, error) {
	out := bytes.NewBuffer(append([]byte(nil), rendered.Bytes()...))
	for _, doc := range k.docs {
		out.WriteString("\n---\n")
		out.WriteString(doc)
	}
	return out, nil
}

// isSubchartPath: a template of a subchart (parent/charts/<sub>/templates/...),
// not a file the parent keeps under its own templates/charts/.
func isSubchartPath(path string) bool { return helm.SubchartOf(path) != "" }

// subchartDocuments are prev's subchart objects and hooks, each annotated
// with its template path.
func subchartDocuments(prev *release.Release) ([]string, error) {
	var docs []string
	add := func(doc, path string) error {
		if path == "" || !isSubchartPath(path) {
			return nil
		}
		annotated, err := withPath(doc, path)
		if err == nil && annotated != "" {
			docs = append(docs, annotated)
		}
		return err
	}
	for _, part := range helm.SplitDocuments(prev.Manifest) {
		if err := add(part, sourceOf(part)); err != nil {
			return nil, err
		}
	}
	for _, hook := range prev.Hooks {
		if hook == nil {
			continue
		}
		if err := add(hook.Manifest, hook.Path); err != nil {
			return nil, err
		}
	}
	return docs, nil
}

// sourceOf is the template path a manifest document's "# Source:" header
// names, "" without one.
func sourceOf(doc string) string {
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, sourcePrefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, sourcePrefix))
		}
	}
	return ""
}

// withPath sets the filename annotation on one YAML document; "" for a
// document without an object (comments only). kyaml, as Helm's own
// post-render step uses, keeps the document's key order and style, so the
// carried-over objects read the same in the next revision's manifest.
func withPath(doc, path string) (string, error) {
	// Helm writes the "# Source" header itself from the annotation.
	body := stripHeadComments(doc)
	if strings.TrimSpace(body) == "" {
		return "", nil
	}
	node, err := kyaml.Parse(body)
	if err != nil {
		return "", err
	}
	if node.IsNilOrEmpty() {
		return "", nil
	}
	if err := node.PipeE(kyaml.SetAnnotation(postRenderFilenameAnnotation, path)); err != nil {
		return "", err
	}
	return node.String()
}

// stripHeadComments drops the comment and blank lines before the document's
// first content line (the "# Source: ..." header). Nothing after it is
// touched: a "#" line inside a block scalar (a script's shebang, a config
// file's comments) is data.
func stripHeadComments(doc string) string {
	lines := strings.Split(doc, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			return strings.Join(lines[i:], "\n")
		}
	}
	return ""
}

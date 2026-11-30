// manifest.go splits a release's rendered manifest into its objects. Helm
// writes each template's output after a "---" line and a "# Source: <path>"
// comment; the path tells which subchart a template belongs to
// (parent/charts/<sub>/templates/..., nested subcharts repeat charts/<sub>).
package helm

import (
	"strings"

	"sigs.k8s.io/yaml"
)

// ManifestObject is one object of a rendered manifest.
type ManifestObject struct {
	APIVersion string
	Kind       string
	Namespace  string // as written; empty when the template leaves it out
	Name       string
	Source     string
	Subchart   string // "" for the chart itself, "a" or "a/b" for subcharts
	// Keep: annotated helm.sh/resource-policy: keep — an uninstall leaves it.
	Keep bool
	// FluxOwner: "namespace/name" of the Flux HelmRelease that labelled the
	// object (helm-controller labels everything it installs); "" otherwise.
	FluxOwner string
	// ChartLabel: the object's helm.sh/chart label ("<chart>-<version>" by
	// the charts' convention); "" when it has none.
	ChartLabel string
}

// ChartLabel is the label charts put their name and version in.
const ChartLabel = "helm.sh/chart"

// Labels Flux's helm-controller puts on the objects of a release it manages.
const (
	fluxNameLabel      = "helm.toolkit.fluxcd.io/name"
	fluxNamespaceLabel = "helm.toolkit.fluxcd.io/namespace"
)

// ResourcePolicyAnnotation and ResourcePolicyKeep mark an object Helm never
// deletes with its release.
const (
	ResourcePolicyAnnotation = "helm.sh/resource-policy"
	ResourcePolicyKeep       = "keep"
)

type objectHead struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name        string            `json:"name"`
		Namespace   string            `json:"namespace"`
		Annotations map[string]string `json:"annotations"`
		Labels      map[string]string `json:"labels"`
	} `json:"metadata"`
}

func fluxOwnerOf(labels map[string]string) string {
	name := labels[fluxNameLabel]
	if name == "" {
		return ""
	}
	return labels[fluxNamespaceLabel] + "/" + name
}

const sourcePrefix = "# Source: "

// SplitManifest returns the objects of manifest in order. Documents that are
// empty, comments only, or not a Kubernetes object (no kind) are skipped.
func SplitManifest(manifest string) []ManifestObject {
	var objects []ManifestObject
	for _, doc := range SplitDocuments(manifest) {
		source := ""
		for _, line := range strings.Split(doc, "\n") {
			if strings.HasPrefix(line, sourcePrefix) {
				source = strings.TrimSpace(strings.TrimPrefix(line, sourcePrefix))
				break
			}
		}
		var head objectHead
		if err := yaml.Unmarshal([]byte(doc), &head); err != nil || head.Kind == "" {
			continue
		}
		objects = append(objects, ManifestObject{
			APIVersion: head.APIVersion,
			Kind:       head.Kind,
			Namespace:  head.Metadata.Namespace,
			Name:       head.Metadata.Name,
			Source:     source,
			Subchart:   SubchartOf(source),
			Keep:       strings.ToLower(strings.TrimSpace(head.Metadata.Annotations[ResourcePolicyAnnotation])) == ResourcePolicyKeep,
			FluxOwner:  fluxOwnerOf(head.Metadata.Labels),
			ChartLabel: head.Metadata.Labels[ChartLabel],
		})
	}
	return objects
}

// SplitDocuments splits YAML at "---" lines (each document trimmed, empty
// ones dropped).
func SplitDocuments(manifest string) []string {
	var docs []string
	var current strings.Builder
	flush := func() {
		if text := strings.TrimSpace(current.String()); text != "" {
			docs = append(docs, text)
		}
		current.Reset()
	}
	for _, line := range strings.Split(manifest, "\n") {
		if strings.TrimRight(line, " \t\r") == "---" {
			flush()
			continue
		}
		current.WriteString(line)
		current.WriteByte('\n')
	}
	flush()
	return docs
}

// SubchartOf names the subchart a template path belongs to: the segments after
// each "charts" directory before "templates" ("" for the chart itself).
func SubchartOf(source string) string {
	parts := strings.Split(source, "/")
	var subs []string
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] == "templates" {
			break
		}
		if parts[i] == "charts" {
			subs = append(subs, parts[i+1])
			i++
		}
	}
	return strings.Join(subs, "/")
}

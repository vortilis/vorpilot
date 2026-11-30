// crds.go reads the custom resource definitions a chart carries in crds/ —
// what an install creates before anything else. The preview needs them before
// they exist: their group/versions for the render's capabilities, their
// group, plural and scope to review permissions on the custom resources the
// chart creates, and the definitions themselves to dry-run.
package helm

import (
	"fmt"

	"sigs.k8s.io/yaml"
)

// CRD is one custom resource definition of a chart.
type CRD struct {
	// Name is the definition's metadata.name (<plural>.<group>).
	Name       string
	Group      string
	Kind       string
	Plural     string
	Versions   []string
	Namespaced bool
	// Manifest is the definition's YAML document.
	Manifest string
}

// APIVersions are the "group/version" and "group/version/Kind" entries the
// CRD adds to a cluster's API versions (as Helm's capabilities list them).
func (c CRD) APIVersions() []string {
	out := make([]string, 0, 2*len(c.Versions))
	for _, version := range c.Versions {
		out = append(out, c.Group+"/"+version, c.Group+"/"+version+"/"+c.Kind)
	}
	return out
}

// ParseCRDs reads the definitions in docs (files of crds/, each one or more
// YAML documents); a document that is not a definition is skipped.
func ParseCRDs(docs []string) ([]CRD, error) {
	var out []CRD
	for _, file := range docs {
		for _, doc := range SplitDocuments(file) {
			var raw struct {
				Kind     string `json:"kind"`
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
				Spec struct {
					Group string `json:"group"`
					Names struct {
						Kind   string `json:"kind"`
						Plural string `json:"plural"`
					} `json:"names"`
					Scope    string `json:"scope"`
					Versions []struct {
						Name string `json:"name"`
					} `json:"versions"`
				} `json:"spec"`
			}
			if err := yaml.Unmarshal([]byte(doc), &raw); err != nil {
				return nil, fmt.Errorf("crds: %w", err)
			}
			if raw.Kind != "CustomResourceDefinition" {
				continue
			}
			crd := CRD{
				Name: raw.Metadata.Name, Group: raw.Spec.Group, Kind: raw.Spec.Names.Kind,
				Plural: raw.Spec.Names.Plural, Namespaced: raw.Spec.Scope != "Cluster", Manifest: doc,
			}
			for _, v := range raw.Spec.Versions {
				crd.Versions = append(crd.Versions, v.Name)
			}
			out = append(out, crd)
		}
	}
	return out, nil
}

// CRDFor is the definition among crds that serves apiVersion and kind.
func CRDFor(crds []CRD, apiVersion, kind string) (CRD, bool) {
	for _, crd := range crds {
		if crd.Kind != kind {
			continue
		}
		for _, version := range crd.Versions {
			if crd.Group+"/"+version == apiVersion {
				return crd, true
			}
		}
	}
	return CRD{}, false
}

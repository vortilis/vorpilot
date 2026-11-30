// schema.go checks values against a chart's values.schema.json the way Helm
// does — the chart's schema over its coalesced values, then each subchart's
// over its own part — but with a schema compiler that loads nothing.
//
// Helm's own check resolves a schema's $ref through loaders for file:, http:
// and https: (pkg/chart/common/util/jsonschema.go): the chart's author picks
// what Scout reads from its file system or fetches over the network, outside
// the chart client's guard, before any permission is checked. The chart can
// come from a release Secret anyone allowed to write Secrets could forge, or
// from a public catalog. So upgrades and installs run with Helm's check off and
// this one first: references inside the schema itself and the draft meta-schemas the
// compiler carries work; any other reference fails the check with its reason.
package ops

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	ci "helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
)

// schemaURL is the name the schema is compiled under (as Helm names it).
const schemaURL = "file:///values.schema.json"

// validateValues checks the user's values, coalesced with the chart's
// defaults, against every schema in the chart tree — the tree as Helm
// renders it: dependencies processed first (aliases, conditions and tags,
// import-values), on a copy, since processing changes the chart.
func validateValues(chrt *chart.Chart, user map[string]any) error {
	processed := dependencyCopy(chrt)
	if err := chartutil.ProcessDependencies(processed, user); err != nil {
		return fmt.Errorf("chart dependencies processing failed: %w", err)
	}
	values, err := util.CoalesceValues(processed, user)
	if err != nil {
		return err
	}
	if err := validateTree(processed, values); err != nil {
		return fmt.Errorf("values don't meet the specifications of the schema(s) in the following chart(s):\n%w", err)
	}
	return nil
}

// dependencyCopy copies what processing dependencies changes — the
// metadata's dependency list and its entries, the subcharts — sharing the rest
// (templates, files, schemas) with c. The values are shared: processing
// replaces a chart's values, never changes them in place. A nil dependency
// list stays nil: processing treats it apart from an empty one.
func dependencyCopy(c *chart.Chart) *chart.Chart {
	out := *c
	if c.Metadata != nil {
		meta := *c.Metadata
		if c.Metadata.Dependencies != nil {
			meta.Dependencies = make([]*chart.Dependency, len(c.Metadata.Dependencies))
			for i, d := range c.Metadata.Dependencies {
				entry := *d
				meta.Dependencies[i] = &entry
			}
		}
		out.Metadata = &meta
	}
	subs := make([]*chart.Chart, 0, len(c.Dependencies()))
	for _, sub := range c.Dependencies() {
		subs = append(subs, dependencyCopy(sub))
	}
	out.SetDependencies(subs...)
	return &out
}

// validateTree checks values against chrt's schema and each subchart's part
// against the subchart's, collecting every failure.
func validateTree(chrt ci.Charter, values map[string]any) error {
	accessor, err := ci.NewAccessor(chrt)
	if err != nil {
		return err
	}
	var failures strings.Builder
	if schema := accessor.Schema(); schema != nil {
		if err := validateOne(values, schema); err != nil {
			fmt.Fprintf(&failures, "%s:\n%s\n", accessor.Name(), err)
		}
	}
	for _, sub := range accessor.Dependencies() {
		subAccessor, err := ci.NewAccessor(sub)
		if err != nil {
			return err
		}
		raw, ok := values[subAccessor.Name()]
		if !ok || raw == nil {
			continue
		}
		part, ok := raw.(map[string]any)
		if !ok {
			fmt.Fprintf(&failures, "%s:\ninvalid type for values: expected object (map), got %T\n", subAccessor.Name(), raw)
			continue
		}
		if err := validateTree(sub, part); err != nil {
			failures.WriteString(err.Error())
		}
	}
	if failures.Len() > 0 {
		return fmt.Errorf("%s", failures.String())
	}
	return nil
}

// validateOne checks values against one schema with a compiler that has no
// loaders: a $ref outside the schema cannot be followed.
func validateOne(values map[string]any, schemaJSON []byte) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("unable to validate schema: %v", r)
		}
	}()
	schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	if err != nil {
		return err
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	if err := compiler.AddResource(schemaURL, schema); err != nil {
		return err
	}
	validator, err := compiler.Compile(schemaURL)
	if err != nil {
		return fmt.Errorf("the schema cannot be used (a reference outside it is not followed): %w", err)
	}
	if err := validator.Validate(values); err != nil {
		// The first line only names the schema's internal address.
		text := err.Error()
		if first, rest, ok := strings.Cut(text, "\n"); ok && strings.HasPrefix(first, "jsonschema validation failed") {
			text = strings.TrimSpace(rest)
		}
		return errors.New(text)
	}
	return nil
}

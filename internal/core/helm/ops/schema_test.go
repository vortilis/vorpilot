// schema_test.go pins the values check: a schema's reference to a URL or a
// file is not followed (no request, no read) and fails the check, references
// inside the schema and a draft meta-schema work, a violation is reported,
// a subchart's schema checks its own part of the values, and the tree checked
// is the one Helm renders (aliases, disabled subcharts) without changing the
// chart.
package ops

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	chart "helm.sh/helm/v4/pkg/chart/v2"
)

func chartWithSchema(name, schema string, deps ...*chart.Chart) *chart.Chart {
	c := &chart.Chart{Metadata: &chart.Metadata{Name: name, Version: "1.0.0", APIVersion: "v2"}, Values: map[string]any{}}
	if schema != "" {
		c.Schema = []byte(schema)
	}
	for _, dep := range deps {
		c.AddDependency(dep)
	}
	return c
}

func TestASchemaReferenceOutsideTheSchemaIsNotFollowed(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"type":"object"}`))
	}))
	defer server.Close()
	secret := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(secret, []byte(`{"type":"object"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, ref := range map[string]string{"url": server.URL + "/s.json", "file": "file://" + secret} {
		c := chartWithSchema("web", `{"$ref":"`+ref+`"}`)
		err := validateValues(c, map[string]any{"a": 1})
		if err == nil || !strings.Contains(err.Error(), "reference outside it is not followed") {
			t.Errorf("%s reference: %v", name, err)
		}
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("the schema made %d requests", got)
	}
}

func TestSchemaChecksWorkWithoutLoaders(t *testing.T) {
	schema := `{
	  "$schema": "http://json-schema.org/draft-07/schema#",
	  "definitions": {"port": {"type": "integer", "minimum": 1}},
	  "type": "object",
	  "properties": {"port": {"$ref": "#/definitions/port"}}
	}`
	c := chartWithSchema("web", schema)
	if err := validateValues(c, map[string]any{"port": 8080}); err != nil {
		t.Fatalf("valid values: %v", err)
	}
	if err := validateValues(c, map[string]any{"port": 0}); err == nil || !strings.Contains(err.Error(), "web:") ||
		strings.Contains(err.Error(), "file:///") {
		t.Fatalf("a violation: %v", err)
	}
	sub := chartWithSchema("db", `{"type":"object","properties":{"size":{"type":"string"}}}`)
	parent := chartWithSchema("app", "", sub)
	if err := validateValues(parent, map[string]any{"db": map[string]any{"size": 3}}); err == nil || !strings.Contains(err.Error(), "db:") {
		t.Fatalf("a subchart's violation: %v", err)
	}
	if err := validateValues(parent, map[string]any{"db": map[string]any{"size": "large"}}); err != nil {
		t.Fatalf("a subchart's valid part: %v", err)
	}
}

func TestTheSchemaChecksTheTreeHelmRenders(t *testing.T) {
	strict := `{"type":"object","properties":{"size":{"type":"string"}}}`
	parent := chartWithSchema("app", "", chartWithSchema("redis", strict), chartWithSchema("db", strict))
	parent.Metadata.Dependencies = []*chart.Dependency{
		{Name: "redis", Alias: "cache", Version: "1.0.0"},
		{Name: "db", Version: "1.0.0", Condition: "db.enabled"},
	}
	bad := map[string]any{"size": 3}
	// An alias: the subchart's part is under the alias.
	if err := validateValues(parent, map[string]any{"cache": bad}); err == nil || !strings.Contains(err.Error(), "cache:") {
		t.Fatalf("an aliased subchart's violation: %v", err)
	}
	// A disabled subchart is not rendered, so not checked.
	if err := validateValues(parent, map[string]any{"db": map[string]any{"enabled": false, "size": 3}}); err != nil {
		t.Fatalf("a disabled subchart: %v", err)
	}
	// A chart listing no dependencies but vendoring one is processed as Helm
	// does: nested subcharts under a false condition stay (the parent's nil
	// list returns early), so their schema still applies.
	leaf := chartWithSchema("leaf", strict)
	mid := chartWithSchema("mid", "", leaf)
	mid.Metadata.Dependencies = []*chart.Dependency{{Name: "leaf", Version: "1.0.0", Condition: "leaf.enabled"}}
	vendoring := chartWithSchema("top", "", mid)
	copied := dependencyCopy(vendoring)
	if copied.Metadata.Dependencies != nil || len(copied.Dependencies()) != 1 || len(copied.Dependencies()[0].Dependencies()) != 1 {
		t.Fatalf("copy: deps %v, subcharts %d", copied.Metadata.Dependencies, len(copied.Dependencies()))
	}
	if err := validateValues(vendoring, map[string]any{"mid": map[string]any{"leaf": map[string]any{"enabled": false, "size": 3}}}); err == nil {
		t.Fatal("a nested subchart Helm keeps escaped its schema")
	}
	// The chart itself is left as it was for Helm to process.
	if len(parent.Dependencies()) != 2 || parent.Metadata.Dependencies[1].Enabled || parent.Dependencies()[0].Name() != "redis" {
		t.Fatalf("the chart changed: %d %+v", len(parent.Dependencies()), parent.Metadata.Dependencies[1])
	}
}

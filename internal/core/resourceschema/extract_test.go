// extract_test.go covers Extract on real documents of a live cluster (a built-in
// kind with $ref + allOf, a CRD with an inline schema, a CRD without one) and
// on small synthetic ones (recursion, numbers, limits, reference escaping).
package resourceschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func readFixtureSchemas(t *testing.T, name string) map[string]json.RawMessage {
	t.Helper()
	schemas, err := ReadSchemas(bytes.NewReader(loadFixture(t, name)))
	if err != nil {
		t.Fatalf("ReadSchemas(%s): %v", name, err)
	}
	return schemas
}

func decodeResult(t *testing.T, result Result) (map[string]any, map[string]any) {
	t.Helper()
	var schema, definitions map[string]any
	if err := json.Unmarshal(result.Schema, &schema); err != nil {
		t.Fatalf("schema JSON: %v", err)
	}
	if err := json.Unmarshal(result.Definitions, &definitions); err != nil {
		t.Fatalf("definitions JSON: %v", err)
	}
	return schema, definitions
}

func properties(t *testing.T, node any) map[string]any {
	t.Helper()
	m, ok := node.(map[string]any)
	if !ok {
		t.Fatalf("node is %T, want an object", node)
	}
	props, ok := m["properties"].(map[string]any)
	if !ok {
		t.Fatalf("node has no properties: %v", m)
	}
	return props
}

func TestExtractBuiltInKind(t *testing.T) {
	result, err := Extract(readFixtureSchemas(t, "apps_v1"), GVK{Group: "apps", Version: "v1", Kind: "Deployment"}, 1<<20)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	schema, definitions := decodeResult(t, result)
	props := properties(t, schema)
	if _, ok := props["status"]; ok {
		t.Error("root status must be dropped")
	}
	spec, _ := props["spec"].(map[string]any)
	if spec["$ref"] != "#/components/schemas/io.k8s.api.apps.v1.DeploymentSpec" || spec["allOf"] != nil {
		t.Errorf("spec must be the merged $ref, got %v", spec)
	}
	if spec["description"] != "Specification of the desired behavior of the Deployment." {
		t.Errorf("spec keeps its own description, got %v", spec["description"])
	}
	for _, name := range []string{
		"io.k8s.api.apps.v1.DeploymentSpec", "io.k8s.api.core.v1.PodTemplateSpec", "io.k8s.api.core.v1.PodSpec",
		"io.k8s.api.core.v1.Container", "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta",
		"io.k8s.apimachinery.pkg.apis.meta.v1.LabelSelector", "io.k8s.apimachinery.pkg.util.intstr.IntOrString",
	} {
		if _, ok := definitions[name]; !ok {
			t.Errorf("missing definition %s", name)
		}
	}
	for _, name := range []string{"io.k8s.api.apps.v1.DeploymentStatus", "io.k8s.api.apps.v1.DaemonSet"} {
		if _, ok := definitions[name]; ok {
			t.Errorf("unreachable definition %s was sent", name)
		}
	}
	if strings.Contains(string(result.Schema)+string(result.Definitions), `"allOf":[{"$ref"`) {
		t.Error("a single-element allOf around a $ref was left unmerged")
	}
	assertDescriptionsTrimmed(t, schema)
	for _, definition := range definitions {
		assertDescriptionsTrimmed(t, definition)
	}
}

// assertDescriptionsTrimmed walks every object and checks string descriptions.
func assertDescriptionsTrimmed(t *testing.T, node any) {
	t.Helper()
	switch v := node.(type) {
	case map[string]any:
		if d, ok := v["description"].(string); ok && utf8.RuneCountInString(d) > maxDescriptionRunes+1 {
			t.Fatalf("description of %d runes: %.60q…", utf8.RuneCountInString(d), d)
		}
		for _, child := range v {
			assertDescriptionsTrimmed(t, child)
		}
	case []any:
		for _, child := range v {
			assertDescriptionsTrimmed(t, child)
		}
	}
}

func TestExtractInlineCRD(t *testing.T) {
	result, err := Extract(readFixtureSchemas(t, "cert-manager.io_v1"),
		GVK{Group: "cert-manager.io", Version: "v1", Kind: "Certificate"}, 1<<20)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	schema, definitions := decodeResult(t, result)
	spec := properties(t, schema)["spec"].(map[string]any)
	if required, _ := spec["required"].([]any); len(required) != 2 {
		t.Errorf("spec.required = %v, want issuerRef and secretName", spec["required"])
	}
	metadata := properties(t, schema)["metadata"].(map[string]any)
	if metadata["$ref"] != "#/components/schemas/io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta" {
		t.Errorf("metadata = %v", metadata)
	}
	if _, ok := definitions["io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta"]; !ok {
		t.Error("ObjectMeta must be in the definitions")
	}
}

func TestExtractCRDWithoutSchema(t *testing.T) {
	result, err := Extract(readFixtureSchemas(t, "zoo669.example.com_v1"),
		GVK{Group: "zoo669.example.com", Version: "v1", Kind: "Mouse"}, 1<<20)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	schema, _ := decodeResult(t, result)
	if _, ok := properties(t, schema)["metadata"]; !ok {
		t.Errorf("Mouse schema = %v", schema)
	}
}

func TestExtractSchemaWithSeveralKinds(t *testing.T) {
	// DeleteOptions lists one GVK per group-version of the cluster.
	schemas := readFixtureSchemas(t, "zoo669.example.com_v1")
	for _, gvk := range []GVK{{Group: "apps", Version: "v1", Kind: "DeleteOptions"}, {Group: "", Version: "v1", Kind: "DeleteOptions"}} {
		if _, err := Extract(schemas, gvk, 1<<20); err != nil {
			t.Errorf("Extract(%v): %v", gvk, err)
		}
	}
}

func TestExtractKindNotFound(t *testing.T) {
	schemas := readFixtureSchemas(t, "apps_v1")
	for _, gvk := range []GVK{
		{Group: "apps", Version: "v1", Kind: "Pod"},
		{Group: "apps", Version: "v2", Kind: "Deployment"},
		{Group: "extensions", Version: "v1", Kind: "Deployment"},
	} {
		if _, err := Extract(schemas, gvk, 1<<20); !errors.Is(err, ErrKindNotFound) {
			t.Errorf("Extract(%v) = %v, want ErrKindNotFound", gvk, err)
		}
	}
}

func TestExtractResponseLimit(t *testing.T) {
	_, err := Extract(readFixtureSchemas(t, "apps_v1"), GVK{Group: "apps", Version: "v1", Kind: "Deployment"}, 10<<10)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("Extract = %v, want ErrResponseTooLarge", err)
	}
}

const testGVK = `"x-kubernetes-group-version-kind":[{"group":"g","version":"v1","kind":"K"}]`

func TestExtractRecursiveComponents(t *testing.T) {
	schemas := map[string]json.RawMessage{
		"K": json.RawMessage(`{` + testGVK + `,"properties":{"spec":{"$ref":"#/components/schemas/A"}}}`),
		"A": json.RawMessage(`{"properties":{"b":{"$ref":"#/components/schemas/B"},"self":{"items":{"$ref":"#/components/schemas/A"}}}}`),
		"B": json.RawMessage(`{"properties":{"a":{"allOf":[{"$ref":"#/components/schemas/A"}]},"missing":{"$ref":"#/components/schemas/Gone"}}}`),
		"C": json.RawMessage(`{"type":"string"}`),
	}
	result, err := Extract(schemas, GVK{Group: "g", Version: "v1", Kind: "K"}, 1<<20)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	_, definitions := decodeResult(t, result)
	if len(definitions) != 2 || definitions["A"] == nil || definitions["B"] == nil {
		t.Fatalf("definitions = %v, want A and B", definitions)
	}
}

func TestExtractNormalizesNodes(t *testing.T) {
	long := strings.Repeat("я", maxDescriptionRunes+50)
	schemas := map[string]json.RawMessage{
		"K": json.RawMessage(`{` + testGVK + `,"required":["spec","status"],"properties":{` +
			`"spec":{"description":"` + long + `","properties":{` +
			`"n":{"type":"integer","maximum":9223372036854775807},` +
			`"wrapped":{"description":"own","default":{},"allOf":[{"description":"inner","type":"object","allOf":[{"$ref":"#/components/schemas/a~1b"}]}]},` +
			`"many":{"allOf":[{"$ref":"#/components/schemas/X"},{"$ref":"#/components/schemas/Y"}]}}},` +
			`"status":{"$ref":"#/components/schemas/S"}}}`),
		"a/b": json.RawMessage(`{"type":"object"}`),
		"X":   json.RawMessage(`{"type":"object"}`),
		"Y":   json.RawMessage(`{"type":"object"}`),
		"S":   json.RawMessage(`{"type":"object"}`),
	}
	result, err := Extract(schemas, GVK{Group: "g", Version: "v1", Kind: "K"}, 1<<20)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if !strings.Contains(string(result.Schema), "9223372036854775807") {
		t.Error("a 64-bit maximum lost precision")
	}
	schema, definitions := decodeResult(t, result)
	if required := schema["required"].([]any); len(required) != 1 || required[0] != "spec" {
		t.Errorf("required = %v, want [spec]", required)
	}
	spec := properties(t, schema)["spec"].(map[string]any)
	if d := spec["description"].(string); utf8.RuneCountInString(d) != maxDescriptionRunes+1 || !strings.HasSuffix(d, "…") {
		t.Errorf("description not cut: %d runes", utf8.RuneCountInString(d))
	}
	wrapped := properties(t, spec)["wrapped"].(map[string]any)
	if wrapped["description"] != "own" || wrapped["type"] != "object" || wrapped["$ref"] != "#/components/schemas/a~1b" {
		t.Errorf("nested single allOf merged wrongly: %v", wrapped)
	}
	many := properties(t, spec)["many"].(map[string]any)
	if list, _ := many["allOf"].([]any); len(list) != 2 {
		t.Errorf("a two-element allOf must stay: %v", many)
	}
	for _, name := range []string{"a/b", "X", "Y"} {
		if definitions[name] == nil {
			t.Errorf("missing definition %s", name)
		}
	}
	if definitions["S"] != nil {
		t.Error("a component reachable only through the root status was sent")
	}
}

// apply_parse_test.go — the manifest reader: formats, separators, lists, errors.
package operations

import (
	"strings"
	"testing"
)

const parseCM = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %s\n"

func cmDoc(name string) string { return strings.Replace(parseCM, "%s", name, 1) }

// parsedNames lists "Kind/name" of the parsed objects, in order.
func parsedNames(t *testing.T, manifest string) []string {
	t.Helper()
	objects, err := parseManifest(manifest)
	if err != nil {
		t.Fatalf("parseManifest: %v", err)
	}
	out := make([]string, 0, len(objects))
	for _, o := range objects {
		out = append(out, o.GetKind()+"/"+o.GetName())
	}
	return out
}

func TestParseManifest_Formats(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		want     []string
	}{
		{"block YAML", "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\nspec:\n  containers:\n  - name: nginx\n    image: nginx\n", []string{"Pod/p"}},
		{"flow YAML starting with a brace", "{apiVersion: v1, kind: ConfigMap, metadata: {name: x, namespace: default}, data: {k: v}}", []string{"ConfigMap/x"}},
		{"JSON object", `{"apiVersion": "v1", "kind": "Service", "metadata": {"name": "s"}, "spec": {"ports": [{"port": 80}]}}`, []string{"Service/s"}},
		{"JSON stream", `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}}` + "\n" + `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"b"}}`, []string{"ConfigMap/a", "ConfigMap/b"}},
		{"several documents", cmDoc("a") + "---\n" + cmDoc("b") + "---\n" + cmDoc("c"), []string{"ConfigMap/a", "ConfigMap/b", "ConfigMap/c"}},
		{"separator with trailing spaces", cmDoc("a") + "---   \n" + cmDoc("b"), []string{"ConfigMap/a", "ConfigMap/b"}},
		{"separator with a comment", cmDoc("a") + "--- # the second one\n" + cmDoc("b"), []string{"ConfigMap/a", "ConfigMap/b"}},
		{"CRLF line ends", strings.ReplaceAll(cmDoc("a")+"---\n"+cmDoc("b"), "\n", "\r\n"), []string{"ConfigMap/a", "ConfigMap/b"}},
		{"empty and comment-only documents", "---\n---\n# nothing here\n---\n" + cmDoc("a") + "---\n---\n", []string{"ConfigMap/a"}},
		{"JSON then YAML", `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"j"}}` + "\n---\n" + cmDoc("b"), []string{"ConfigMap/j", "ConfigMap/b"}},
		{"only comments", "# nothing\n---\n", nil},
		{"null and tilde documents", "null\n---\n~\n---\n" + cmDoc("a"), []string{"ConfigMap/a"}},
		{"a byte order mark", "\xef\xbb\xbf" + cmDoc("a"), []string{"ConfigMap/a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parsedNames(t, tt.manifest)
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseManifest_ListsExpand(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		want     []string
	}{
		{"JSON array", `[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}},{"apiVersion":"v1","kind":"Secret","metadata":{"name":"b"}}]`, []string{"ConfigMap/a", "Secret/b"}},
		{"kind List", "apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n- apiVersion: v1\n  kind: Secret\n  metadata: {name: b}\n", []string{"ConfigMap/a", "Secret/b"}},
		{"a typed list with items", `{"apiVersion":"v1","kind":"ConfigMapList","items":[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}}]}`, []string{"ConfigMap/a"}},
		{"a list inside a list", "apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: List\n  items:\n  - apiVersion: v1\n    kind: ConfigMap\n    metadata: {name: inner}\n", []string{"ConfigMap/inner"}},
		{"a List among documents keeps the order", cmDoc("a") + "---\napiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: b}\n---\n" + cmDoc("c"), []string{"ConfigMap/a", "ConfigMap/b", "ConfigMap/c"}},
		{"kind List without items is empty", "apiVersion: v1\nkind: List\n", nil},
		{"a kind ending in List without items is an object", "apiVersion: example.com/v1\nkind: AllowList\nmetadata:\n  name: x\nspec:\n  items: [a]\n", []string{"AllowList/x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parsedNames(t, tt.manifest)
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseManifest_IntegersStayIntegers(t *testing.T) {
	objects, err := parseManifest("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: d\nspec:\n  replicas: 3\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := objects[0].Object["spec"].(map[string]interface{})["replicas"].(int64); !ok || got != 3 {
		t.Fatalf("replicas = %#v, want int64 3", objects[0].Object["spec"].(map[string]interface{})["replicas"])
	}
}

// YAML 1.1 values keep the meaning Scout always gave them (sigs.k8s.io/yaml).
func TestParseManifest_YAML11Values(t *testing.T) {
	objects, err := parseManifest("apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\nspec:\n  hostNetwork: yes\n  mode: 0644\n  label: '0644'\n")
	if err != nil {
		t.Fatal(err)
	}
	spec := objects[0].Object["spec"].(map[string]interface{})
	if spec["hostNetwork"] != true || spec["mode"] != int64(420) || spec["label"] != "0644" {
		t.Fatalf("spec = %#v", spec)
	}
}

func TestParseManifest_Errors(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		contains []string
	}{
		{"invalid YAML names its document", cmDoc("a") + "---\napiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  invalid-indentation-here\nspec:\n", []string{"document 2"}},
		{"text after a separator", cmDoc("a") + "--- x\n" + cmDoc("b"), []string{"invalid Yaml document separator"}},
		{"missing apiVersion", `{"kind": "Pod", "metadata": {"name": "test"}}`, []string{"document 1", "missing apiVersion"}},
		{"missing kind", `{"apiVersion": "v1", "metadata": {"name": "test"}}`, []string{"document 1", "missing kind"}},
		{"missing both", "metadata:\n  name: x\n", []string{"missing apiVersion and kind"}},
		{"a list item without a kind", "apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  metadata: {name: a}\n", []string{"document 1, item 1", "missing kind"}},
		{"an array item that is not an object", `[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}}, 7]`, []string{"document 1, item 2", "not a Kubernetes object"}},
		{"a scalar document", cmDoc("a") + "---\njust text\n", []string{"document 2", "not a Kubernetes object"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseManifest(tt.manifest)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, s := range tt.contains {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not contain %q", err, s)
				}
			}
		})
	}
}

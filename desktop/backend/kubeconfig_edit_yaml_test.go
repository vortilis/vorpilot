// kubeconfig_edit_yaml_test.go — the YAML edits of one kubeconfig file: each
// operation read back by client-go; comments, flow style and long base64
// kept; values YAML 1.1 would not read as strings quoted; `contexts: null`,
// an empty list, an empty file, a file of comments only and one ending in
// "---"; CRLF line ends and the sequence indent style kept.
package backend

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

var longData = strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo", 60)

var gcloudStyle = `apiVersion: v1
# clusters written by gcloud
clusters:
- cluster:
    certificate-authority-data: ` + longData + `
    server: https://1.2.3.4
  name: prod
- cluster: {server: "https://stage.example.com:6443", insecure-skip-tls-verify: true}
  name: stage
contexts:
- context:
    cluster: prod
    namespace: payments
    user: prod # the gcloud user
  name: prod
- context: {cluster: stage, user: prod}
  name: stage
current-context: stage
kind: Config
preferences: {}
users:
- name: prod
  user:
    token: t
`

// editYAML applies fn to input and returns the result as text and as client-go reads it.
func editYAML(t *testing.T, input string, fn func(*kubeconfigDocument) error) (string, *clientcmdapi.Config) {
	t.Helper()
	document, err := parseKubeconfigDocument([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if err := fn(document); err != nil {
		t.Fatal(err)
	}
	out, err := document.bytes()
	if err != nil {
		t.Fatal(err)
	}
	config, err := clientcmd.Load(out)
	if err != nil {
		t.Fatalf("client-go cannot read the result: %s\n%s", loadErrorHead(err), out)
	}
	return string(out), config
}

// loadErrorHead keeps a test failure free of the fixture's secrets: client-go's
// error after its first colon may print whole lists.
func loadErrorHead(err error) string {
	return strings.SplitN(err.Error(), ":", 2)[0]
}

func TestEditYAMLKeepsTheFile(t *testing.T) {
	out, config := editYAML(t, gcloudStyle, func(d *kubeconfigDocument) error { return d.renameContext("stage", "stage-2") })
	for _, kept := range []string{"# clusters written by gcloud", "# the gcloud user", longData, `{cluster: stage, user: prod}`, "preferences: {}"} {
		if !strings.Contains(out, kept) {
			t.Errorf("lost %.40q", kept)
		}
	}
	if config.Contexts["stage-2"] == nil || config.Contexts["stage"] != nil {
		t.Errorf("contexts = %v", keysOf(config.Contexts))
	}
	if strings.Index(out, "clusters:") > strings.Index(out, "contexts:") {
		t.Error("key order changed")
	}
}

func TestEditYAMLOperations(t *testing.T) {
	_, config := editYAML(t, gcloudStyle, func(d *kubeconfigDocument) error { return d.deleteEntry(kindContext, "stage") })
	if len(config.Contexts) != 1 {
		t.Errorf("after delete: %v", keysOf(config.Contexts))
	}
	_, config = editYAML(t, gcloudStyle, func(d *kubeconfigDocument) error { return d.setContextField("prod", "namespace", "") })
	if config.Contexts["prod"].Namespace != "" || config.Contexts["prod"].AuthInfo != "prod" {
		t.Errorf("namespace removed: %+v", config.Contexts["prod"])
	}
	_, config = editYAML(t, gcloudStyle, func(d *kubeconfigDocument) error { return d.setContextField("stage", "cluster", "prod") })
	if config.Contexts["stage"].Cluster != "prod" {
		t.Errorf("re-pointed: %+v", config.Contexts["stage"])
	}
	_, config = editYAML(t, gcloudStyle, func(d *kubeconfigDocument) error { d.setCurrentContext("prod"); return nil })
	if config.CurrentContext != "prod" {
		t.Errorf("current-context = %q", config.CurrentContext)
	}
	_, config = editYAML(t, gcloudStyle, func(d *kubeconfigDocument) error { d.appendContext("new", "prod", "prod", "ns"); return nil })
	if c := config.Contexts["new"]; c == nil || c.Cluster != "prod" || c.AuthInfo != "prod" || c.Namespace != "ns" {
		t.Errorf("appended: %+v", config.Contexts["new"])
	}
	document, _ := parseKubeconfigDocument([]byte(gcloudStyle))
	if err := document.renameContext("absent", "x"); err != errEntryNotFound {
		t.Errorf("rename of an absent context: %v", err)
	}
}

const commentedKubeconfig = `apiVersion: v1
kind: Config
clusters:
- {name: c, cluster: {server: "https://c"}}
contexts:
- name: a
  context: {cluster: c}
#- context:
#    cluster: c
#  name: old
- name: b
  context: {cluster: c}
# ===== PRODUCTION (do not touch) =====
- name: p1
  context: {cluster: c}
`

// TestEditYAMLDeleteKeepsCommentsAround: a commented-out entry and a section
// heading around a deleted entry are not its own and stay in the file.
func TestEditYAMLDeleteKeepsCommentsAround(t *testing.T) {
	comments := func(text string) int { return strings.Count(text, "#") }
	for _, names := range [][]string{{"b"}, {"p1"}, {"a", "b", "p1"}} {
		out, config := editYAML(t, commentedKubeconfig, func(d *kubeconfigDocument) error {
			for _, name := range names {
				if err := d.deleteEntry(kindContext, name); err != nil {
					return err
				}
			}
			return nil
		})
		if comments(out) != comments(commentedKubeconfig) || !strings.Contains(out, "#  name: old") || !strings.Contains(out, "PRODUCTION") {
			t.Errorf("delete %v lost comments:\n%s", names, out)
		}
		if len(config.Contexts) != 3-len(names) {
			t.Errorf("delete %v: contexts %v", names, keysOf(config.Contexts))
		}
	}
}

// TestEditYAMLKeepsJSON: a kubeconfig written as JSON stays JSON after an edit.
func TestEditYAMLKeepsJSON(t *testing.T) {
	input := `{"apiVersion": "v1", "kind": "Config", "clusters": [{"name": "c", "cluster": {"server": "https://c", "insecure-skip-tls-verify": true}}], "contexts": [{"name": "a", "context": {"cluster": "c"}}]}`
	out, config := editYAML(t, input, func(d *kubeconfigDocument) error {
		d.appendContext("n", "c", "", "ns")
		d.setCurrentContext("n")
		return d.setContextField("a", "namespace", "x")
	})
	if !json.Valid([]byte(out)) {
		t.Errorf("not JSON any more:\n%s", out)
	}
	if config.Contexts["n"] == nil || config.CurrentContext != "n" || config.Contexts["a"].Namespace != "x" {
		t.Errorf("config = %+v", config)
	}
}

func TestEditYAMLQuotesNonStrings(t *testing.T) {
	for _, name := range []string{"123", "1e3", "0123", "yes", "no", "on", "null", "~", "true", "a: b #c", "arn:aws:eks:eu-west-1:123:cluster/x"} {
		_, config := editYAML(t, gcloudStyle, func(d *kubeconfigDocument) error { return d.renameContext("stage", name) })
		if config.Contexts[name] == nil {
			t.Errorf("rename to %q: contexts %v", name, keysOf(config.Contexts))
		}
		_, config = editYAML(t, gcloudStyle, func(d *kubeconfigDocument) error { return d.setContextField("prod", "namespace", name) })
		if config.Contexts["prod"].Namespace != name {
			t.Errorf("namespace %q read back as %q", name, config.Contexts["prod"].Namespace)
		}
	}
}

func TestEditYAMLEmptyLists(t *testing.T) {
	inputs := map[string]string{
		"null":          "apiVersion: v1\nkind: Config\nclusters:\n- {name: c, cluster: {server: https://c}}\ncontexts: null\nusers: null\n",
		"no value":      "apiVersion: v1\nkind: Config\ncontexts:\nclusters:\n- {name: c, cluster: {server: https://c}}\n",
		"flow":          "apiVersion: v1\nkind: Config\ncontexts: []\nclusters:\n- {name: c, cluster: {server: https://c}}\n",
		"empty file":    "",
		"comments only": "# kept\n",
	}
	for name, input := range inputs {
		out, config := editYAML(t, input, func(d *kubeconfigDocument) error { d.appendContext("new", "c", "", ""); return nil })
		if config.Contexts["new"] == nil || config.Contexts["new"].Cluster != "c" {
			t.Errorf("%s: contexts %v\n%s", name, keysOf(config.Contexts), out)
		}
		if name == "comments only" && !strings.Contains(out, "# kept") {
			t.Errorf("comments only: comment lost\n%s", out)
		}
	}
}

// TestEditYAMLTrailingDocumentMarker: a file ending in "---" (an empty second
// document, which the page counts as one) is edited.
func TestEditYAMLTrailingDocumentMarker(t *testing.T) {
	_, config := editYAML(t, gcloudStyle+"---\n", func(d *kubeconfigDocument) error { return d.renameContext("stage", "s") })
	if config.Contexts["s"] == nil || len(config.Contexts) != 2 {
		t.Errorf("contexts = %v", keysOf(config.Contexts))
	}
}

func TestEditYAMLLineEndsAndIndent(t *testing.T) {
	crlf := strings.ReplaceAll(gcloudStyle, "\n", "\r\n")
	out, _ := editYAML(t, crlf, func(d *kubeconfigDocument) error { return d.renameContext("stage", "s") })
	if strings.Count(out, "\n") != strings.Count(out, "\r\n") {
		t.Error("CRLF not kept")
	}
	wide := "apiVersion: v1\nkind: Config\ncontexts:\n  - name: a\n    context: {cluster: c}\nclusters:\n  - name: c\n    cluster: {server: https://c}\n"
	out, _ = editYAML(t, wide, func(d *kubeconfigDocument) error { return d.renameContext("a", "b") })
	if !strings.Contains(out, "\n  - name: b") {
		t.Errorf("wide sequence style not kept:\n%s", out)
	}
}

func keysOf[V any](m map[string]V) []string {
	return sortedKeys(m)
}

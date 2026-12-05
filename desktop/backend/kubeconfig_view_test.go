// kubeconfig_view_test.go — buildKubeconfigView over files in a temporary
// directory: the merge (first file wins a name, current-context from the first
// file that sets one), shadowed definitions, references to missing or another
// file's definitions, unused clusters and users, missing and broken files,
// labels, and parity with client-go's own merge (rules.Load).
package backend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
)

var viewNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

const viewFirstFile = `apiVersion: v1
kind: Config
clusters:
- name: shared
  cluster: {server: "https://a.example.com"}
- name: prod
  cluster: {server: "https://prod.example.com"}
contexts:
- name: prod
  context: {cluster: prod, user: oidc, namespace: payments}
- name: twice
  context: {cluster: prod, user: oidc}
users:
- name: oidc
  user: {token: opaque-token}
`

const viewSecondFile = `apiVersion: v1
kind: Config
current-context: stage
clusters:
- name: shared
  cluster: {server: "https://b.example.com"}
- name: lonely
  cluster: {server: "https://lonely.example.com"}
- name: relative
  cluster:
    server: "https://relative.example.com"
    certificate-authority: certs/ca.crt
contexts:
- name: stage
  context: {cluster: shared, user: ghost}
- name: broken
  context: {cluster: nowhere, user: oidc}
- name: no-cluster
  context: {user: oidc}
- name: twice
  context: {cluster: shared}
- name: rel
  context: {cluster: relative}
users:
- name: unused
  user: {token: plain-token}
`

func writeViewFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// twoFileView builds the view of the two fixture files with a missing file
// between them.
func twoFileView(t *testing.T) (KubeconfigView, string, string) {
	t.Helper()
	dir := t.TempDir()
	first := writeViewFile(t, dir, "first.yaml", viewFirstFile)
	second := writeViewFile(t, filepath.Join(dir, "other"), "second.yaml", viewSecondFile)
	missing := filepath.Join(dir, "missing.yaml")
	return buildKubeconfigView([]string{first, "", missing, second, first}, viewNow), first, second
}

func findContext(t *testing.T, view KubeconfigView, id string) KubeconfigViewContext {
	t.Helper()
	for _, c := range view.Contexts {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("context %s not in the view", id)
	return KubeconfigViewContext{}
}

func findCluster(t *testing.T, view KubeconfigView, id string) KubeconfigViewCluster {
	t.Helper()
	for _, c := range view.Clusters {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("cluster %s not in the view", id)
	return KubeconfigViewCluster{}
}

// problemCodes returns the codes of the problems of one entity ("" for file- and list-level ones).
func problemCodes(view KubeconfigView, entityID string) []string {
	var codes []string
	for _, p := range view.Problems {
		if p.EntityID == entityID {
			codes = append(codes, p.Code)
		}
	}
	return codes
}

func hasCode(codes []string, code string) bool {
	for _, c := range codes {
		if c == code {
			return true
		}
	}
	return false
}

func TestKubeconfigViewFiles(t *testing.T) {
	view, first, second := twoFileView(t)
	if len(view.Files) != 3 {
		t.Fatalf("files = %d, want 3 (empty entry and repeat skipped)", len(view.Files))
	}
	if view.Files[0].Path != first || view.Files[0].Order != 1 || !view.Files[0].Exists || view.Files[0].Contexts != 2 {
		t.Errorf("first file = %+v", view.Files[0])
	}
	if view.Files[1].Exists || view.Files[1].Order != 2 {
		t.Errorf("missing file = %+v", view.Files[1])
	}
	if view.Files[2].Path != second || view.Files[2].Order != 3 || view.Files[2].Modified == "" || view.Files[2].Size == 0 {
		t.Errorf("second file = %+v", view.Files[2])
	}
	if !hasCode(problemCodes(view, ""), "file-missing") {
		t.Error("a missing file is not reported")
	}
	if view.LoadFails || view.Partial {
		t.Errorf("loadFails=%v partial=%v for readable files", view.LoadFails, view.Partial)
	}
}

func TestKubeconfigViewMerge(t *testing.T) {
	view, first, second := twoFileView(t)
	if view.CurrentContext != "stage" {
		t.Errorf("currentContext = %q, want the second file's (the first sets none)", view.CurrentContext)
	}

	shadowed := findContext(t, view, "context:3:twice")
	if shadowed.ShadowedBy != first || shadowed.ClusterID != "" {
		t.Errorf("shadowed context = %+v", shadowed)
	}
	if !hasCode(problemCodes(view, shadowed.ID), "shadowed") {
		t.Error("an overridden context is not reported")
	}
	if c := findCluster(t, view, "cluster:3:shared"); c.ShadowedBy != first || c.Used {
		t.Errorf("shadowed cluster = %+v", c)
	}

	prod := findContext(t, view, "context:1:prod")
	if prod.ClusterID != "cluster:1:prod" || prod.UserID != "user:1:oidc" || prod.Namespace != "payments" || prod.Current {
		t.Errorf("prod = %+v", prod)
	}
	if stage := findContext(t, view, "context:3:stage"); !stage.Current || stage.File != second {
		t.Errorf("stage = %+v", stage)
	}
}

func TestKubeconfigViewReferences(t *testing.T) {
	view, _, _ := twoFileView(t)

	stage := findContext(t, view, "context:3:stage")
	if stage.ClusterID != "cluster:1:shared" || stage.UserID != "" {
		t.Errorf("stage refs = cluster %q user %q", stage.ClusterID, stage.UserID)
	}
	codes := problemCodes(view, stage.ID)
	if !hasCode(codes, "context-foreign-definition") || !hasCode(codes, "context-missing-user") {
		t.Errorf("stage problems = %v", codes)
	}
	if codes := problemCodes(view, "context:3:broken"); !hasCode(codes, "context-missing-cluster") {
		t.Errorf("broken problems = %v", codes)
	}
	if codes := problemCodes(view, "context:3:no-cluster"); !hasCode(codes, "context-no-cluster") {
		t.Errorf("no-cluster problems = %v", codes)
	}
	if codes := problemCodes(view, "cluster:3:lonely"); !hasCode(codes, "unused") {
		t.Errorf("lonely problems = %v", codes)
	}
	if codes := problemCodes(view, "user:3:unused"); !hasCode(codes, "unused") {
		t.Errorf("unused user problems = %v", codes)
	}
	if !findCluster(t, view, "cluster:1:prod").Used {
		t.Error("prod is used by a context")
	}
}

// TestKubeconfigViewRelativePaths: a relative path resolves against its own
// file's directory; a missing CA of a used cluster is reported.
func TestKubeconfigViewRelativePaths(t *testing.T) {
	view, _, second := twoFileView(t)
	relative := findCluster(t, view, "cluster:3:relative")
	want := filepath.Join(filepath.Dir(second), "certs", "ca.crt")
	if relative.CAFile != want || relative.TLS != "ca-file" {
		t.Errorf("relative = %+v, want caFile %s", relative, want)
	}
	if codes := problemCodes(view, relative.ID); !hasCode(codes, "file-reference-missing") {
		t.Errorf("relative problems = %v", codes)
	}
}

func TestKubeconfigViewProblemsSorted(t *testing.T) {
	view, _, _ := twoFileView(t)
	last := -1
	for _, p := range view.Problems {
		rank := severityRank[p.Severity]
		if rank < last {
			t.Fatalf("problems not sorted by severity: %+v", view.Problems)
		}
		last = rank
	}
}

// TestKubeconfigViewParityWithClientGo: every definition the view puts in
// effect is the one client-go's merge keeps, and current-context matches.
func TestKubeconfigViewParityWithClientGo(t *testing.T) {
	dir := t.TempDir()
	first := writeViewFile(t, dir, "first.yaml", viewFirstFile)
	second := writeViewFile(t, filepath.Join(dir, "other"), "second.yaml", viewSecondFile)
	paths := []string{first, second}

	merged, err := (&clientcmd.ClientConfigLoadingRules{Precedence: paths}).Load()
	if err != nil {
		t.Fatal(err)
	}
	view := buildKubeconfigView(paths, viewNow)
	if view.CurrentContext != merged.CurrentContext {
		t.Errorf("currentContext = %q, client-go %q", view.CurrentContext, merged.CurrentContext)
	}
	for _, c := range view.Contexts {
		if c.ShadowedBy == "" && merged.Contexts[c.Name].LocationOfOrigin != c.File {
			t.Errorf("context %s from %s, client-go from %s", c.Name, c.File, merged.Contexts[c.Name].LocationOfOrigin)
		}
	}
	for _, c := range view.Clusters {
		if c.ShadowedBy == "" && merged.Clusters[c.Name].LocationOfOrigin != c.File {
			t.Errorf("cluster %s from %s, client-go from %s", c.Name, c.File, merged.Clusters[c.Name].LocationOfOrigin)
		}
	}
	for _, u := range view.Users {
		if u.ShadowedBy == "" && merged.AuthInfos[u.Name].LocationOfOrigin != u.File {
			t.Errorf("user %s from %s, client-go from %s", u.Name, u.File, merged.AuthInfos[u.Name].LocationOfOrigin)
		}
	}
}

// TestKubeconfigViewBrokenFile: a file client-go cannot load fails the whole
// list; it is told by class, and its secrets stay out of the model.
func TestKubeconfigViewBrokenFile(t *testing.T) {
	const token = "broken-file-secret"
	dir := t.TempDir()
	good := writeViewFile(t, dir, "good.yaml", viewFirstFile)
	broken := writeViewFile(t, dir, "broken.yaml", "apiVersion: v1\nkind: Config\nusers:\n"+
		"- name: dev\n  user: {token: "+token+"}\n- name: dev\n  user: {token: "+token+"}\n")

	view := buildKubeconfigView([]string{good, broken}, viewNow)
	if !view.LoadFails || !view.Partial {
		t.Fatalf("loadFails=%v partial=%v", view.LoadFails, view.Partial)
	}
	if !strings.Contains(view.Files[1].Error, `user "dev" is defined more than once`) {
		t.Errorf("broken file error = %q", view.Files[1].Error)
	}
	if !hasCode(problemCodes(view, ""), "file-invalid") {
		t.Error("a broken file is not reported")
	}
	if len(view.Contexts) != 2 {
		t.Errorf("contexts of the readable file = %d, want 2", len(view.Contexts))
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), token) {
		t.Fatal("the model quotes the broken file's token")
	}
}

func TestKubeconfigViewDirectoryFails(t *testing.T) {
	view := buildKubeconfigView([]string{t.TempDir()}, viewNow)
	if !view.LoadFails || view.Files[0].Error == "" {
		t.Errorf("a directory in the list: %+v", view)
	}
}

func TestKubeconfigViewEmptyList(t *testing.T) {
	view := buildKubeconfigView(nil, viewNow)
	if view.Files == nil || view.Contexts == nil || view.Clusters == nil || view.Users == nil || view.Problems == nil {
		t.Errorf("nil slices in %+v", view)
	}
}

func TestKubeconfigViewLabels(t *testing.T) {
	dir := t.TempDir()
	a := writeViewFile(t, filepath.Join(dir, "a"), "config", "apiVersion: v1\nkind: Config\n")
	b := writeViewFile(t, filepath.Join(dir, "b"), "config", "apiVersion: v1\nkind: Config\n")
	c := writeViewFile(t, dir, "solo.yaml", "apiVersion: v1\nkind: Config\n")

	view := buildKubeconfigView([]string{a, b, c}, viewNow)
	want := []string{filepath.Join("a", "config"), filepath.Join("b", "config"), "solo.yaml"}
	for i, file := range view.Files {
		if file.Label != want[i] {
			t.Errorf("label %d = %q, want %q", i, file.Label, want[i])
		}
	}
}

func TestReadFileWithin(t *testing.T) {
	path := writeViewFile(t, t.TempDir(), "big", "0123456789A")
	if _, err := readFileWithin(path, 10); err != errFileTooLarge {
		t.Errorf("over the limit: err = %v, want errFileTooLarge", err)
	}
	data, err := readFileWithin(path, 11)
	if err != nil || string(data) != "0123456789A" {
		t.Errorf("at the limit: %q, %v", data, err)
	}
}

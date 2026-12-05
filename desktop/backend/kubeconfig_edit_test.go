// kubeconfig_edit_test.go — kubeconfig edits end to end on files in a
// temporary directory: every operation and its refusals (name taken or
// invalid, another file's cluster or user, nothing selected, changed since read,
// read-only, unsupported YAML, a file listed twice), current-context written
// where kubectl writes it, a rename of the current context touching two
// files, the delete cascade, mode and symbolic link kept, backups (0600 in a
// 0700 directory, 20 kept), Undo, the roll back of replaced files, and no
// secret of a file in any refusal.
package backend

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const editSecret = "EDIT-SECRET-TOKEN"

const editFirst = `apiVersion: v1
kind: Config
clusters:
- {name: prod, cluster: {server: "https://prod"}}
- {name: lonely, cluster: {server: "https://lonely"}}
contexts:
- {name: prod, context: {cluster: prod, user: oidc}}
- {name: prod-ro, context: {cluster: prod, user: oidc, namespace: ro}}
- {name: twin, context: {cluster: prod, user: oidc}}
users:
- {name: oidc, user: {token: ` + editSecret + `}}
- {name: own, user: {token: t}}
`

const editSecond = `apiVersion: v1
kind: Config
current-context: stage
clusters:
- {name: stage, cluster: {server: "https://stage"}}
- {name: prod, cluster: {server: "https://prod-shadowed"}}
contexts:
- {name: stage, context: {cluster: stage, user: ci}}
- {name: twin, context: {cluster: stage, user: ci}}
users:
- {name: ci, user: {token: c}}
`

type editFixture struct {
	t             *testing.T
	editor        *kubeconfigEditor
	first, second string
	paths         []string
}

func newEditFixture(t *testing.T) *editFixture {
	t.Helper()
	dir := t.TempDir()
	f := &editFixture{
		t:      t,
		first:  writeViewFile(t, dir, "config", editFirst),
		second: writeViewFile(t, filepath.Join(dir, "other"), "stage.yaml", editSecond),
	}
	f.paths = []string{f.first, f.second}
	f.editor = &kubeconfigEditor{
		paths:     func() []string { return f.paths },
		backupDir: filepath.Join(dir, "app", "kubeconfig-backups"),
		now:       func() time.Time { return viewNow },
	}
	return f
}

// request fills the hashes the page would send.
func (f *editFixture) request(req KubeconfigEditRequest) KubeconfigEditRequest {
	req.Hashes = map[string]string{}
	for _, file := range buildKubeconfigView(f.paths, viewNow).Files {
		req.Hashes[file.Path] = file.Hash
	}
	return req
}

func (f *editFixture) edit(req KubeconfigEditRequest) (KubeconfigEditResult, error) {
	return f.editor.edit(f.request(req))
}

func (f *editFixture) mustEdit(req KubeconfigEditRequest) KubeconfigEditResult {
	f.t.Helper()
	result, err := f.edit(req)
	if err != nil {
		f.t.Fatalf("%s: %v", req.Op, err)
	}
	return result
}

func (f *editFixture) load(path string) *loadedConfig {
	f.t.Helper()
	config, err := clientcmd.LoadFromFile(path)
	if err != nil {
		f.t.Fatal(loadErrorHead(err))
	}
	return &loadedConfig{config.CurrentContext, config.Contexts, config.Clusters, config.AuthInfos}
}

type loadedConfig struct {
	current  string
	contexts map[string]*clientcmdapi.Context
	clusters map[string]*clientcmdapi.Cluster
	users    map[string]*clientcmdapi.AuthInfo
}

func editCode(err error) string {
	var refusal *kubeconfigEditError
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	return ""
}

func TestEditRenameCurrentContextWritesTwoFiles(t *testing.T) {
	f := newEditFixture(t)
	result := f.mustEdit(KubeconfigEditRequest{Op: opRenameContext, File: f.second, Name: "stage", NewName: "staging"})
	if len(result.Files) != 2 || result.EditID == "" {
		t.Errorf("result = %+v", result)
	}
	if second := f.load(f.second); second.contexts["staging"] == nil || second.contexts["stage"] != nil {
		t.Errorf("second = %v", keysOf(second.contexts))
	}
	if first := f.load(f.first); first.current != "staging" {
		t.Errorf("current-context written to the first file = %q", first.current)
	}
}

func TestEditRefusals(t *testing.T) {
	f := newEditFixture(t)
	cases := []struct {
		req  KubeconfigEditRequest
		code string
	}{
		{KubeconfigEditRequest{Op: opRenameContext, File: f.first, Name: "prod", NewName: "stage"}, editNameTaken},
		{KubeconfigEditRequest{Op: opRenameContext, File: f.first, Name: "prod", NewName: "a\nb"}, editNameInvalid},
		{KubeconfigEditRequest{Op: opRenameContext, File: f.second, Name: "twin", NewName: "x"}, editOtherFile},
		{KubeconfigEditRequest{Op: opSetCluster, File: f.first, Name: "prod", Value: "stage"}, editOtherFile},
		{KubeconfigEditRequest{Op: opSetUser, File: f.second, Name: "stage", Value: "oidc"}, editOtherFile},
		{KubeconfigEditRequest{Op: opCreateContext, File: f.first, NewName: "n", Cluster: "prod", User: "ci"}, editOtherFile},
		{KubeconfigEditRequest{Op: opDeleteEntries}, editNotFound},
		{KubeconfigEditRequest{Op: opDeleteEntries, Entries: []KubeconfigEntryRef{{kindUser, "absent", f.first}}}, editFileChanged},
		{KubeconfigEditRequest{Op: opRenameContext, File: f.first, Name: "absent", NewName: "x"}, editFileChanged},
		{KubeconfigEditRequest{Op: "format-disk"}, editNotFound},
	}
	for _, tc := range cases {
		_, err := f.edit(tc.req)
		if editCode(err) != tc.code {
			t.Errorf("%s %s: err = %v, want %s", tc.req.Op, tc.req.Name, err, tc.code)
		}
		if err != nil && strings.Contains(err.Error(), editSecret) {
			t.Errorf("%s: the refusal quotes the file", tc.req.Op)
		}
	}
	if data, _ := os.ReadFile(f.first); string(data) != editFirst {
		t.Error("a refused edit wrote the file")
	}
}

func TestEditOperations(t *testing.T) {
	f := newEditFixture(t)
	f.mustEdit(KubeconfigEditRequest{Op: opSetNamespace, File: f.first, Name: "prod", Value: "payments"})
	f.mustEdit(KubeconfigEditRequest{Op: opSetCluster, File: f.first, Name: "prod-ro", Value: "lonely"})
	f.mustEdit(KubeconfigEditRequest{Op: opSetUser, File: f.first, Name: "prod-ro", Value: "own"})
	f.mustEdit(KubeconfigEditRequest{Op: opCreateContext, File: f.second, NewName: "stage-2", Cluster: "stage", User: "ci", Namespace: "ns"})
	f.mustEdit(KubeconfigEditRequest{Op: opDeleteEntries, Entries: []KubeconfigEntryRef{{kindCluster, "prod", f.second}}})
	f.mustEdit(KubeconfigEditRequest{Op: opUseContext, File: f.first, Name: "prod"})

	first, second := f.load(f.first), f.load(f.second)
	if c := first.contexts["prod"]; c.Namespace != "payments" {
		t.Errorf("namespace = %q", c.Namespace)
	}
	if c := first.contexts["prod-ro"]; c.Cluster != "lonely" || c.AuthInfo != "own" {
		t.Errorf("re-pointed = %+v", c)
	}
	if c := second.contexts["stage-2"]; c == nil || c.Cluster != "stage" || c.AuthInfo != "ci" || c.Namespace != "ns" {
		t.Errorf("created = %+v", second.contexts["stage-2"])
	}
	if second.clusters["prod"] != nil {
		t.Error("the overridden cluster was not deleted")
	}
	if first.current != "prod" {
		t.Errorf("current-context = %q", first.current)
	}
}

// deleteContext deletes one context of file, with its unused cluster and user.
func (f *editFixture) deleteContext(file, name string) {
	f.t.Helper()
	f.mustEdit(KubeconfigEditRequest{Op: opDeleteEntries, Entries: []KubeconfigEntryRef{{kindContext, name, file}}, DeleteUnused: true})
}

func TestEditDeleteContextCascade(t *testing.T) {
	f := newEditFixture(t)
	// prod-ro's cluster and user stay: prod and twin use them.
	f.deleteContext(f.first, "prod-ro")
	first := f.load(f.first)
	if first.clusters["prod"] == nil || first.users["oidc"] == nil || first.contexts["prod-ro"] != nil {
		t.Errorf("after prod-ro: contexts %v clusters %v", keysOf(first.contexts), keysOf(first.clusters))
	}
	// twin of the first file goes: the second file's twin takes effect.
	f.deleteContext(f.first, "twin")
	f.deleteContext(f.first, "prod")
	first = f.load(f.first)
	if len(first.contexts) != 0 || first.clusters["prod"] != nil || first.users["oidc"] != nil {
		t.Errorf("after the last: contexts %v clusters %v users %v", keysOf(first.contexts), keysOf(first.clusters), keysOf(first.users))
	}
	if first.clusters["lonely"] == nil || first.users["own"] == nil {
		t.Error("the cascade deleted what the context did not use")
	}
}

func TestEditUseContextSkipsAMissingFirstFile(t *testing.T) {
	f := newEditFixture(t)
	f.paths = []string{filepath.Join(t.TempDir(), "absent"), f.first, f.second}
	f.mustEdit(KubeconfigEditRequest{Op: opUseContext, File: f.second, Name: "stage"})
	if f.load(f.first).current != "stage" {
		t.Error("current-context not in the first existing file")
	}
}

func TestEditRefusesAChangedFile(t *testing.T) {
	f := newEditFixture(t)
	req := f.request(KubeconfigEditRequest{Op: opSetNamespace, File: f.first, Name: "prod", Value: "x"})
	if err := os.WriteFile(f.first, []byte(editFirst+"# edited elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.editor.edit(req); editCode(err) != editFileChanged {
		t.Errorf("err = %v", err)
	}
}

func TestEditRefusesUnsupportedAndReadOnly(t *testing.T) {
	f := newEditFixture(t)
	if err := os.WriteFile(f.first, []byte(editFirst+"---\nkind: Other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.edit(KubeconfigEditRequest{Op: opSetNamespace, File: f.first, Name: "prod", Value: "x"}); editCode(err) != editFileUnsupported {
		t.Errorf("multi-document: err = %v", err)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(f.second, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, err := f.edit(KubeconfigEditRequest{Op: opSetNamespace, File: f.second, Name: "stage", Value: "x"}); editCode(err) != editReadOnly {
		t.Errorf("read-only: err = %v", err)
	}
	if info, _ := os.Stat(f.second); info.Mode().Perm() != 0o400 {
		t.Errorf("read-only file mode now %v", info.Mode().Perm())
	}
}

func TestEditKeepsModeAndLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	f := newEditFixture(t)
	link := filepath.Join(t.TempDir(), "config-link")
	if err := os.Symlink(f.first, link); err != nil {
		t.Fatal(err)
	}
	f.paths = []string{link, f.second}
	f.mustEdit(KubeconfigEditRequest{Op: opSetNamespace, File: link, Name: "prod", Value: "x"})
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if info, _ := os.Stat(f.first); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
	if f.load(f.first).contexts["prod"].Namespace != "x" {
		t.Error("the link's target was not written")
	}
	if matches, _ := filepath.Glob(filepath.Join(filepath.Dir(f.first), ".vorpilot-*.tmp")); len(matches) != 0 {
		t.Errorf("temporary files left: %v", matches)
	}
}

func TestEditRefusesADuplicatedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	f := newEditFixture(t)
	link := filepath.Join(t.TempDir(), "again")
	if err := os.Symlink(f.first, link); err != nil {
		t.Fatal(err)
	}
	f.paths = []string{f.first, link}
	if _, err := f.edit(KubeconfigEditRequest{Op: opDeleteEntries, Entries: []KubeconfigEntryRef{{kindContext, "twin", link}}}); editCode(err) != editFileDuplicated {
		t.Errorf("err = %v", err)
	}
}

func TestEditBackups(t *testing.T) {
	f := newEditFixture(t)
	if err := os.MkdirAll(f.editor.backupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		_ = os.WriteFile(filepath.Join(f.editor.backupDir, "20000101-000000."+string(rune('a'+i))+"-old"), nil, 0o600)
	}
	f.mustEdit(KubeconfigEditRequest{Op: opSetNamespace, File: f.first, Name: "prod", Value: "x"})
	names := backupNames(f.editor.backupDir)
	if len(names) != kubeconfigBackupsKept {
		t.Errorf("backups = %d", len(names))
	}
	newest := filepath.Join(f.editor.backupDir, names[len(names)-1])
	if data, _ := os.ReadFile(newest); string(data) != editFirst {
		t.Error("the newest backup is not the file before the edit")
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(newest); info.Mode().Perm() != 0o600 {
			t.Errorf("backup mode = %v", info.Mode().Perm())
		}
		if info, _ := os.Stat(f.editor.backupDir); info.Mode().Perm() != 0o700 {
			t.Errorf("backup directory mode = %v", info.Mode().Perm())
		}
	}
	if err := f.editor.deleteBackups(); err != nil || len(backupNames(f.editor.backupDir)) != 0 {
		t.Errorf("delete backups: %v", err)
	}
}

func TestEditUndo(t *testing.T) {
	f := newEditFixture(t)
	result := f.mustEdit(KubeconfigEditRequest{Op: opRenameContext, File: f.second, Name: "stage", NewName: "staging"})
	if err := f.editor.undo("other-id"); editCode(err) != editUndoUnavailable {
		t.Errorf("undo of another id: %v", err)
	}
	if err := f.editor.undo(result.EditID); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(f.first); string(data) != editFirst {
		t.Error("the first file was not restored")
	}
	if data, _ := os.ReadFile(f.second); string(data) != editSecond {
		t.Error("the second file was not restored")
	}
	if err := f.editor.undo(result.EditID); editCode(err) != editUndoUnavailable {
		t.Errorf("a second undo: %v", err)
	}

	result = f.mustEdit(KubeconfigEditRequest{Op: opSetNamespace, File: f.first, Name: "prod", Value: "x"})
	if err := os.WriteFile(f.first, []byte(editFirst), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.editor.undo(result.EditID); editCode(err) != editFileChanged {
		t.Errorf("undo over a later change: %v", err)
	}
}

func TestRollBackRestoresReplacedFiles(t *testing.T) {
	path := writeViewFile(t, t.TempDir(), "config", "new\n")
	rollBack([]writtenFile{{target: path, original: []byte("old\n"), writtenHash: fileHash([]byte("new\n")), mode: 0o600}})
	if data, _ := os.ReadFile(path); string(data) != "old\n" {
		t.Errorf("after roll back: %q", data)
	}
	if err := os.WriteFile(path, []byte("someone else\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rollBack([]writtenFile{{target: path, original: []byte("old\n"), writtenHash: fileHash([]byte("new\n")), mode: 0o600}})
	if data, _ := os.ReadFile(path); string(data) != "someone else\n" {
		t.Error("roll back overwrote another writer's file")
	}
}

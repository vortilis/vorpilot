// kubeconfig_view_files_test.go — what the model tells of a file before an
// edit is offered: the hash of the bytes shown, a read-only file or
// directory, YAML the editor would not rewrite faithfully (a second document,
// anchors), and the same file listed twice through a symbolic link.
package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const simpleKubeconfig = "apiVersion: v1\nkind: Config\ncontexts:\n- {name: a, context: {cluster: c}}\nclusters:\n- {name: c, cluster: {server: https://c}}\n"

func TestKubeconfigViewFileHash(t *testing.T) {
	path := writeViewFile(t, t.TempDir(), "config", simpleKubeconfig)
	view := buildKubeconfigView([]string{path}, viewNow)
	sum := sha256.Sum256([]byte(simpleKubeconfig))
	if view.Files[0].Hash != hex.EncodeToString(sum[:]) {
		t.Errorf("hash = %s", view.Files[0].Hash)
	}
	if !view.Files[0].Writable || view.Files[0].Unsupported != "" || view.Files[0].DuplicateOf != "" {
		t.Errorf("a plain file: %+v", view.Files[0])
	}
}

func TestUnsupportedReason(t *testing.T) {
	cases := map[string]string{
		simpleKubeconfig:                    "",
		"---\n" + simpleKubeconfig:          "",
		simpleKubeconfig + "---\n":          "",
		simpleKubeconfig + "---\nkind: x\n": unsupportedDocuments,
		"apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster: &shared {server: https://c}\n- name: d\n  cluster: *shared\n": unsupportedAnchors,
		"":                          "",
		"# only a comment\n":        "",
		"apiVersion: v1\n\tkind: [": unsupportedSyntax,
	}
	for data, want := range cases {
		if got := unsupportedReason([]byte(data)); got != want {
			t.Errorf("unsupportedReason(%q) = %q, want %q", data, got, want)
		}
	}
}

func TestKubeconfigViewUnsupportedFile(t *testing.T) {
	path := writeViewFile(t, t.TempDir(), "config", simpleKubeconfig+"---\nkind: Other\n")
	view := buildKubeconfigView([]string{path}, viewNow)
	if view.Files[0].Unsupported != unsupportedDocuments || !hasCode(problemCodes(view, ""), "file-unsupported") {
		t.Errorf("file = %+v, problems %v", view.Files[0], problemCodes(view, ""))
	}
}

func TestKubeconfigViewReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not stop this user")
	}
	dir := t.TempDir()
	file := writeViewFile(t, dir, "config", simpleKubeconfig)
	if err := os.Chmod(file, 0o400); err != nil {
		t.Fatal(err)
	}
	view := buildKubeconfigView([]string{file}, viewNow)
	if view.Files[0].Writable || !hasCode(problemCodes(view, ""), "file-read-only") {
		t.Errorf("a read-only file: %+v", view.Files[0])
	}

	lockedDir := filepath.Join(t.TempDir(), "locked")
	inLocked := writeViewFile(t, lockedDir, "config", simpleKubeconfig)
	if err := os.Chmod(lockedDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o700) })
	if fileWritable(inLocked) {
		t.Error("a file in a read-only directory counts as writable")
	}
}

func TestKubeconfigViewDuplicatedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	dir := t.TempDir()
	real := writeViewFile(t, dir, "config", simpleKubeconfig)
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	view := buildKubeconfigView([]string{real, link}, viewNow)
	if view.Files[0].DuplicateOf != "" || view.Files[1].DuplicateOf != real {
		t.Errorf("files = %+v", view.Files)
	}
	if !hasCode(problemCodes(view, ""), "file-duplicated") {
		t.Errorf("problems = %v", problemCodes(view, ""))
	}
}

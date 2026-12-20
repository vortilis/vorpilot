// kubeconfig_edit_cloud_test.go — the wizard's entries written through the
// kubeconfig editor, on files in a temporary directory:
//   - into a selected file: comments and the file's own entries kept, the
//     marker loads back, Undo takes the entries away;
//   - into a missing file: created private with the entries, its expected
//     hash the minimal content's, said to be created; Undo leaves it minimal;
//   - created by another program after the preview: refused, left alone;
//   - a refused edit removes the file it created;
//   - a name any file uses, for any kind, is refused;
//   - what the files say of added clusters: marker (for the same identity
//     only), address, names;
//   - API addresses compared with the default port spelled out.
package backend

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// cloudTestEntries prepares awsLikeKubeconfig's entries under name.
func cloudTestEntries(t *testing.T, name string) *cloudEntries {
	t.Helper()
	entries, err := prepareCloudEntries([]byte(awsLikeKubeconfig), testCluster, name, cloudPin{}, testRules())
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// cloudHashes are the hashes a preview of target would send.
func cloudHashes(f *editFixture, target string) map[string]string {
	return readCloudKnown(withTarget(f.paths, target)).hashes
}

func TestAddCloudEntries_SelectedFile(t *testing.T) {
	f := newEditFixture(t)
	original, err := os.ReadFile(f.second)
	if err != nil {
		t.Fatal(err)
	}
	commented := "# kept comment\n" + string(original)
	if err := os.WriteFile(f.second, []byte(commented), 0o600); err != nil {
		t.Fatal(err)
	}
	result, created, err := f.editor.addCloudEntries(f.second, cloudHashes(f, f.second), []*cloudEntries{cloudTestEntries(t, "aws-new")})
	if err != nil || created {
		t.Fatalf("err %v, created %v", err, created)
	}
	written, _ := os.ReadFile(f.second)
	if !strings.Contains(string(written), "# kept comment") {
		t.Error("the file's comment was lost")
	}
	loaded := f.load(f.second)
	if loaded.contexts["stage"] == nil || loaded.contexts["aws-new"] == nil || !hasMarker(loaded.clusters["aws-new"].Extensions) {
		t.Fatalf("after the write: contexts %v", loaded.contexts)
	}
	if err := f.editor.undo(result.EditID); err != nil {
		t.Fatal(err)
	}
	if back, _ := os.ReadFile(f.second); string(back) != commented {
		t.Fatal("Undo did not restore the file")
	}
}

func TestAddCloudEntries_CreatesMissingFile(t *testing.T) {
	f := newEditFixture(t)
	target := filepath.Join(filepath.Dir(f.first), "new", "vendors.yaml")
	hashes := cloudHashes(f, target)
	if hashes[target] != "" {
		t.Fatalf("a missing file has hash %q", hashes[target])
	}
	result, created, err := f.editor.addCloudEntries(target, hashes, []*cloudEntries{cloudTestEntries(t, "aws-new")})
	if err != nil || !created {
		t.Fatalf("err %v, created %v", err, created)
	}
	if f.load(target).contexts["aws-new"] == nil {
		t.Fatal("the entries are not in the new file")
	}
	defer func() {
		// Undo takes the entries back and leaves the file it created minimal.
		if err := f.editor.undo(result.EditID); err != nil {
			t.Fatal(err)
		}
		if back, _ := os.ReadFile(target); string(back) != minimalKubeconfig {
			t.Fatalf("after Undo the file holds %q", back)
		}
	}()
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(target)
		dir, _ := os.Stat(filepath.Dir(target))
		if info.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
			t.Errorf("modes: file %v, directory %v", info.Mode().Perm(), dir.Mode().Perm())
		}
	}
}

func TestAddCloudEntries_CreatedMeanwhile(t *testing.T) {
	f := newEditFixture(t)
	target := filepath.Join(filepath.Dir(f.first), "vendors.yaml")
	hashes := cloudHashes(f, target)
	theirs := "apiVersion: v1\nkind: Config\n# theirs\n"
	if err := os.WriteFile(target, []byte(theirs), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := f.editor.addCloudEntries(target, hashes, []*cloudEntries{cloudTestEntries(t, "aws-new")})
	if editCode(err) != editFileChanged {
		t.Fatalf("err = %v, want %s", err, editFileChanged)
	}
	if got, _ := os.ReadFile(target); string(got) != theirs {
		t.Fatal("the other program's file was changed")
	}
}

func TestAddCloudEntries_RefusalRemovesCreatedFile(t *testing.T) {
	f := newEditFixture(t)
	target := filepath.Join(filepath.Dir(f.first), "vendors.yaml")
	// "stage" is a context of the second file.
	_, created, err := f.editor.addCloudEntries(target, cloudHashes(f, target), []*cloudEntries{cloudTestEntries(t, "stage")})
	if editCode(err) != editNameTaken || created {
		t.Fatalf("err = %v, want %s", err, editNameTaken)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("the file the refused edit created is still there")
	}
}

func TestAddCloudEntries_NameTakenByAnyKind(t *testing.T) {
	f := newEditFixture(t)
	for _, name := range []string{"lonely", "own", "prod-ro"} { // a cluster, a user, a context
		_, _, err := f.editor.addCloudEntries(f.second, cloudHashes(f, f.second), []*cloudEntries{cloudTestEntries(t, name)})
		if editCode(err) != editNameTaken {
			t.Errorf("%s: err = %v, want %s", name, err, editNameTaken)
		}
	}
	twice := []*cloudEntries{cloudTestEntries(t, "same"), cloudTestEntries(t, "same")}
	if _, _, err := f.editor.addCloudEntries(f.second, cloudHashes(f, f.second), twice); editCode(err) != editNameTaken {
		t.Errorf("a name twice in one write: err = %v", err)
	}
}

func TestReadCloudKnown(t *testing.T) {
	f := newEditFixture(t)
	if _, _, err := f.editor.addCloudEntries(f.second, cloudHashes(f, f.second), []*cloudEntries{cloudTestEntries(t, "aws-new")}); err != nil {
		t.Fatal(err)
	}
	known := readCloudKnown(f.paths)
	if got := known.added(testCluster); got != "marker" {
		t.Errorf("the written cluster: added = %q", got)
	}
	otherIdentity := testCluster
	otherIdentity.Identity = "staging"
	if got := known.added(otherIdentity); got != "" {
		t.Errorf("the written cluster through another identity: added = %q", got)
	}
	if got := known.added(CloudCluster{ID: "other", Server: "HTTPS://Stage:443"}); got != "server" {
		t.Errorf("a cluster at stage's address: added = %q", got)
	}
	if got := known.added(CloudCluster{ID: "other", Server: "https://elsewhere"}); got != "" {
		t.Errorf("an unknown cluster: added = %q", got)
	}
	for _, name := range []string{"aws-new", "lonely", "oidc", "twin"} {
		if !known.names[name] {
			t.Errorf("name %q not known", name)
		}
	}
}

func TestNormalizeServerURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://Name-DNS.hcp.westeurope.azmk8s.io:443": "https://name-dns.hcp.westeurope.azmk8s.io:443",
		"https://name-dns.hcp.westeurope.azmk8s.io":     "https://name-dns.hcp.westeurope.azmk8s.io:443",
		"https://10.0.0.1/":                             "https://10.0.0.1:443",
		"https://rancher/k8s/clusters/c-1/":             "https://rancher:443/k8s/clusters/c-1",
		"http://localhost":                              "http://localhost:80",
		"":                                              "",
	} {
		if got := normalizeServerURL(in); got != want {
			t.Errorf("normalizeServerURL(%q) = %q, want %q", in, got, want)
		}
	}
}

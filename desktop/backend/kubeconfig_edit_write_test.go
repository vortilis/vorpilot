// kubeconfig_edit_write_test.go — the write path of an edit: a file another
// program holds client-go's lock of is not written (and a file of the same
// edit already replaced is put back), backups never overwrite one another and
// pruning keeps the write's own, a roll back that could not put a file back
// is named in the refusal, Undo is refused on a file that became read-only,
// and the same file listed twice is caught by identity, not by path.
package backend

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEditRefusesALockedFile(t *testing.T) {
	f := newEditFixture(t)
	lock := f.first + ".lock"
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Renaming the current context writes both files: whichever is replaced
	// first is put back when the locked one is refused.
	_, err := f.edit(KubeconfigEditRequest{Op: opRenameContext, File: f.second, Name: "stage", NewName: "staging"})
	if editCode(err) != editBusy {
		t.Errorf("err = %v", err)
	}
	if data, _ := os.ReadFile(f.first); string(data) != editFirst {
		t.Error("the locked file was written")
	}
	if data, _ := os.ReadFile(f.second); string(data) != editSecond {
		t.Error("the other file of the edit was not put back")
	}
	if _, err := os.Stat(lock); err != nil {
		t.Error("another program's lock was removed")
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	f.mustEdit(KubeconfigEditRequest{Op: opRenameContext, File: f.second, Name: "stage", NewName: "staging"})
	for _, path := range []string{f.first, f.second} {
		if _, err := os.Stat(path + ".lock"); err == nil {
			t.Errorf("the edit left %s.lock", filepath.Base(path))
		}
	}
}

func TestWriteBackupNeverOverwrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "backups")
	target := filepath.Join(t.TempDir(), "config")
	first, err := writeBackup(dir, target, []byte("one"), viewNow)
	if err != nil {
		t.Fatal(err)
	}
	second, err := writeBackup(dir, target, []byte("two"), viewNow)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("both backups are %s", first)
	}
	for name, want := range map[string]string{first: "one", second: "two"} {
		if data, _ := os.ReadFile(filepath.Join(dir, name)); string(data) != want {
			t.Errorf("%s = %q, want %q", name, data, want)
		}
	}
}

func TestPruneBackupsKeepsTheWritesOwn(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// "a" is the oldest by name but this write's own: it stays.
	pruneBackups(dir, 2, map[string]bool{"a": true})
	if got := strings.Join(backupNames(dir), ","); got != "a,e" {
		t.Errorf("kept %s", got)
	}
}

func TestWithRollBackNamesTheStuckFiles(t *testing.T) {
	err := withRollBack(editError(editBusy, "config is being written."), []string{"stage.yaml"})
	if editCode(err) != editBusy || !strings.Contains(err.Error(), "stage.yaml keeps part of the edit") {
		t.Errorf("err = %v", err)
	}
	if err := withRollBack(editError(editBusy, "x."), nil); err.Error() != "busy: x." {
		t.Errorf("nothing stuck: %v", err)
	}
}

func TestUndoRefusesAReadOnlyFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not stop this user")
	}
	f := newEditFixture(t)
	result := f.mustEdit(KubeconfigEditRequest{Op: opSetNamespace, File: f.first, Name: "prod", Value: "x"})
	edited, _ := os.ReadFile(f.first)
	if err := os.Chmod(f.first, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := f.editor.undo(result.EditID); editCode(err) != editReadOnly {
		t.Errorf("err = %v", err)
	}
	if data, _ := os.ReadFile(f.first); string(data) != string(edited) {
		t.Error("undo replaced a read-only file")
	}
}

// TestKubeconfigViewDuplicatedByIdentity: a hard link, and another letter
// case on a case-insensitive volume, are the same file under another path.
func TestKubeconfigViewDuplicatedByIdentity(t *testing.T) {
	dir := t.TempDir()
	real := writeViewFile(t, dir, "config", simpleKubeconfig)
	hard := filepath.Join(dir, "hard.yaml")
	if err := os.Link(real, hard); err != nil {
		t.Fatal(err)
	}
	if view := buildKubeconfigView([]string{real, hard}, viewNow); view.Files[1].DuplicateOf != real {
		t.Errorf("hard link: %+v", view.Files[1])
	}

	upper := filepath.Join(dir, "CONFIG")
	if _, err := os.Stat(upper); err != nil {
		return // a case-sensitive volume: another file, or none
	}
	if view := buildKubeconfigView([]string{real, upper}, viewNow); view.Files[1].DuplicateOf != real {
		t.Errorf("another letter case: %+v", view.Files[1])
	}
}

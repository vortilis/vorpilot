// kubeconfig_edit_delete_test.go — deleting a selection: a user takes the
// contexts using it and their now unused clusters, an overridden context and
// cluster taking effect are named; what a remaining context uses is kept with
// the reason; a cluster reached only through a context of another file stays;
// several rows across files are one edit Undo reverts whole; what is written
// is what the preview named; a change of any file of the list refuses both;
// the preview refuses a file that cannot be edited.
package backend

import (
	"os"
	"reflect"
	"runtime"
	"testing"
)

func (f *editFixture) preview(entries []KubeconfigEntryRef, deleteUnused bool) KubeconfigDeletePreview {
	f.t.Helper()
	preview, err := f.editor.previewDelete(f.request(KubeconfigEditRequest{Op: opDeleteEntries, Entries: entries, DeleteUnused: deleteUnused}))
	if err != nil {
		f.t.Fatal(err)
	}
	return preview
}

// TestDeleteWritesThePreview: what the edit deletes is what the preview named,
// and it keeps what the preview kept.
func TestDeleteWritesThePreview(t *testing.T) {
	f := newEditFixture(t)
	entries := []KubeconfigEntryRef{{kindContext, "prod", f.first}}
	preview := f.preview(entries, true)
	f.mustEdit(KubeconfigEditRequest{Op: opDeleteEntries, Entries: entries, DeleteUnused: true})
	first := f.load(f.first)
	if first.contexts["prod"] != nil || first.clusters["prod"] == nil || first.users["oidc"] == nil || len(preview.Kept) != 2 {
		t.Errorf("written %v %v %v, preview %+v", keysOf(first.contexts), keysOf(first.clusters), keysOf(first.users), preview)
	}
}

// TestDeleteRefusesAChangeOfAFileItDoesNotWrite: what stays depends on every
// file, so a change of a file the delete does not write refuses it too.
func TestDeleteRefusesAChangeOfAFileItDoesNotWrite(t *testing.T) {
	f := newEditFixture(t)
	req := f.request(KubeconfigEditRequest{Op: opDeleteEntries, Entries: []KubeconfigEntryRef{{kindContext, "prod", f.first}}, DeleteUnused: true})
	if err := os.WriteFile(f.second, []byte(editSecond+"# changed elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.editor.previewDelete(req); editCode(err) != editFileChanged {
		t.Errorf("preview: err = %v", err)
	}
	if _, err := f.editor.edit(req); editCode(err) != editFileChanged {
		t.Errorf("edit: err = %v", err)
	}
	if data, _ := os.ReadFile(f.first); string(data) != editFirst {
		t.Error("the first file was written")
	}
}

func TestDeleteSelectionOfAUser(t *testing.T) {
	f := newEditFixture(t)
	preview := f.preview([]KubeconfigEntryRef{{kindUser, "oidc", f.first}}, true)
	want := []KubeconfigEntryRef{
		{kindCluster, "prod", f.first},
		{kindContext, "prod", f.first},
		{kindContext, "prod-ro", f.first},
		{kindContext, "twin", f.first},
		{kindUser, "oidc", f.first},
	}
	if !reflect.DeepEqual(preview.Deleted, want) {
		t.Errorf("deleted = %+v", preview.Deleted)
	}
	revealed := []KubeconfigEntryRef{{kindCluster, "prod", f.second}, {kindContext, "twin", f.second}}
	if !reflect.DeepEqual(preview.Revealed, revealed) || len(preview.Kept) != 0 {
		t.Errorf("revealed = %+v, kept = %+v", preview.Revealed, preview.Kept)
	}

	f.mustEdit(KubeconfigEditRequest{Op: opDeleteEntries, Entries: []KubeconfigEntryRef{{kindUser, "oidc", f.first}}, DeleteUnused: true})
	first := f.load(f.first)
	if len(first.contexts) != 0 || first.users["oidc"] != nil || first.clusters["prod"] != nil || first.clusters["lonely"] == nil {
		t.Errorf("after: contexts %v clusters %v users %v", keysOf(first.contexts), keysOf(first.clusters), keysOf(first.users))
	}
}

func TestDeleteSelectionKeepsWhatOthersUse(t *testing.T) {
	f := newEditFixture(t)
	preview := f.preview([]KubeconfigEntryRef{{kindContext, "prod", f.first}}, true)
	if !reflect.DeepEqual(preview.Deleted, []KubeconfigEntryRef{{kindContext, "prod", f.first}}) {
		t.Errorf("deleted = %+v", preview.Deleted)
	}
	kept := []KubeconfigKeptEntry{
		{Kind: kindCluster, Name: "prod", File: f.first, Reason: `used by context "prod-ro"`},
		{Kind: kindUser, Name: "oidc", File: f.first, Reason: `used by context "prod-ro"`},
	}
	if !reflect.DeepEqual(preview.Kept, kept) {
		t.Errorf("kept = %+v", preview.Kept)
	}
	// Without deleteUnused the context goes alone, nothing is weighed.
	if preview := f.preview([]KubeconfigEntryRef{{kindContext, "prod", f.first}}, false); len(preview.Kept) != 0 {
		t.Errorf("kept without deleteUnused = %+v", preview.Kept)
	}
}

func TestDeleteSelectionAcrossFilesIsOneEdit(t *testing.T) {
	f := newEditFixture(t)
	entries := []KubeconfigEntryRef{{kindContext, "stage", f.second}, {kindCluster, "lonely", f.first}}
	result := f.mustEdit(KubeconfigEditRequest{Op: opDeleteEntries, Entries: entries, DeleteUnused: true})
	if len(result.Files) != 2 {
		t.Errorf("files = %v", result.Files)
	}
	second := f.load(f.second)
	if second.contexts["stage"] != nil || second.clusters["stage"] != nil || second.users["ci"] != nil {
		t.Errorf("second after: %v %v %v", keysOf(second.contexts), keysOf(second.clusters), keysOf(second.users))
	}
	if err := f.editor.undo(result.EditID); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(f.first); string(data) != editFirst {
		t.Error("undo left the first file changed")
	}
	if data, _ := os.ReadFile(f.second); string(data) != editSecond {
		t.Error("undo left the second file changed")
	}
}

func TestDeleteSelectionKeepsAnotherFilesCluster(t *testing.T) {
	f := newEditFixture(t)
	// A context of the second file using the first file's cluster: deleting the
	// context does not reach into the first file.
	cross := `apiVersion: v1
kind: Config
contexts:
- {name: cross, context: {cluster: lonely, user: ci}}
users:
- {name: ci, user: {token: c}}
`
	if err := os.WriteFile(f.second, []byte(cross), 0o600); err != nil {
		t.Fatal(err)
	}
	preview := f.preview([]KubeconfigEntryRef{{kindContext, "cross", f.second}}, true)
	for _, ref := range preview.Deleted {
		if ref.Kind == kindCluster {
			t.Errorf("deleted another file's cluster: %+v", ref)
		}
	}
}

func TestDeletePreviewRefusesAReadOnlyFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not stop this user")
	}
	f := newEditFixture(t)
	if err := os.Chmod(f.second, 0o400); err != nil {
		t.Fatal(err)
	}
	_, err := f.editor.previewDelete(f.request(KubeconfigEditRequest{Op: opDeleteEntries, Entries: []KubeconfigEntryRef{{kindContext, "stage", f.second}}}))
	if editCode(err) != editReadOnly {
		t.Errorf("err = %v", err)
	}
}

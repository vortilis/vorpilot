// kubeconfig_edit.go — the kubeconfig page's structural edits of the user's
// kubeconfig files (Desktop): rename, namespace, re-point, use as current, new
// context, delete a selection with what hangs on it; and Undo of the last
// one. Field edits (server, certificates, credentials) are not offered. The
// add-from-cloud wizard's additions go through the same writing and Undo
// (kubeconfig_edit_cloud.go).
//
// An edit reads the files once (kubeconfig_edit_set.go), decides on that
// model what changes (kubeconfig_edit_plan.go), refuses a file the page saw
// with another hash or that cannot be edited safely, rewrites each changed
// file's YAML (kubeconfig_edit_yaml.go) and checks that client-go reads the
// result as exactly the expected Config before it writes anything
// (kubeconfig_edit_write.go: backup, atomic replace). Refusals are codes with
// a sentence that quotes no file.
//
// Edits run one at a time. Undo restores the files of the last edit from the
// bytes kept in memory, if nobody wrote them since; it is forgotten after it
// runs, at the next edit and when the backups are deleted.
package backend

import (
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// KubeconfigEditResult is a done edit.
type KubeconfigEditResult struct {
	// EditID names the edit for Undo.
	EditID string `json:"editId"`
	// Files are the labels of the files written.
	Files []string `json:"files"`
}

// KubeconfigBackups is what Settings shows of the backups.
type KubeconfigBackups struct {
	Count int    `json:"count"`
	Dir   string `json:"dir"`
}

// kubeconfigEditor runs edits one at a time and remembers the last for Undo.
type kubeconfigEditor struct {
	mu    sync.Mutex
	paths func() []string
	// backupDir is where backups go; "" means the app's (kubeconfigBackupDir),
	// worked out when first needed — after main has settled HOME.
	backupDir string
	now       func() time.Time
	last      *kubeconfigEditRecord
}

// dir is the backups' directory.
func (e *kubeconfigEditor) dir() string {
	if e.backupDir == "" {
		return kubeconfigBackupDir()
	}
	return e.backupDir
}

// kubeconfigEditRecord is the last edit, for Undo.
type kubeconfigEditRecord struct {
	id    string
	files []writtenFile
}

// kubeconfigEdits is the Desktop's editor: the files client-go loads, the
// backups in the app's config directory.
var kubeconfigEdits = &kubeconfigEditor{
	paths: func() []string { return clientcmd.NewDefaultClientConfigLoadingRules().Precedence },
	now:   time.Now,
}

// EditKubeconfig makes one structural edit; the error is "<code>: <sentence>".
func (b *ScoutBackend) EditKubeconfig(req KubeconfigEditRequest) (KubeconfigEditResult, error) {
	return kubeconfigEdits.edit(req)
}

// UndoKubeconfigEdit restores the files of the last edit, named by its id.
func (b *ScoutBackend) UndoKubeconfigEdit(editID string) error {
	return kubeconfigEdits.undo(editID)
}

// GetKubeconfigBackups tells how many backups there are and where.
func (b *ScoutBackend) GetKubeconfigBackups() KubeconfigBackups {
	dir := kubeconfigEdits.dir()
	return KubeconfigBackups{Count: len(backupNames(dir)), Dir: dir}
}

// DeleteKubeconfigBackups deletes every backup (they hold credentials) and
// forgets Undo, which holds the same bytes.
func (b *ScoutBackend) DeleteKubeconfigBackups() error {
	return kubeconfigEdits.deleteBackups()
}

func (e *kubeconfigEditor) edit(req KubeconfigEditRequest) (KubeconfigEditResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applyPlanLocked(e.paths(), req.Hashes, func(set *kubeconfigEditSet) (*editPlan, error) {
		return planEdit(set, req)
	})
}

// applyPlanLocked reads paths, refuses when a file differs from hashes, has
// planner decide the changes on that model, and writes them (backup, atomic
// replace) as one edit Undo can take back. The page's edits and the
// add-from-cloud wizard's both come here. Holds e.mu.
func (e *kubeconfigEditor) applyPlanLocked(paths []string, hashes map[string]string, planner func(*kubeconfigEditSet) (*editPlan, error)) (KubeconfigEditResult, error) {
	now := e.now()
	set := readKubeconfigEditSet(paths, now)
	if err := set.checkHashes(hashes); err != nil {
		return KubeconfigEditResult{}, err
	}
	plan, err := planner(set)
	if err != nil {
		return KubeconfigEditResult{}, err
	}
	writes := make([]*kubeconfigWrite, 0, len(plan.changes))
	for _, change := range plan.changes {
		write, err := e.prepare(set, change)
		if err != nil {
			return KubeconfigEditResult{}, err
		}
		writes = append(writes, write)
	}
	written, err := writeKubeconfigFiles(writes, e.dir(), now)
	if err != nil {
		return KubeconfigEditResult{}, err
	}
	e.last = &kubeconfigEditRecord{id: newEditID(), files: written}
	result := KubeconfigEditResult{EditID: e.last.id, Files: make([]string, 0, len(writes))}
	for _, write := range writes {
		result.Files = append(result.Files, write.label)
	}
	return result, nil
}

// prepare checks one changed file and renders its new content (its hash was
// checked with the others', checkHashes).
func (e *kubeconfigEditor) prepare(set *kubeconfigEditSet, change *fileChange) (*kubeconfigWrite, error) {
	source := change.source
	if err := set.editable(source); err != nil {
		return nil, err
	}
	result, err := renderChange(change)
	if err != nil {
		return nil, err
	}
	return prepareWrite(source.view.Path, source.view.Label, source.data, result)
}

// renderChange applies change's YAML edits and checks client-go reads the
// result as the original Config with change's edits — nothing else moved.
func renderChange(change *fileChange) ([]byte, error) {
	label := change.source.view.Label
	unsafe := editError(editUnsafe, "the edit of %s could not be made safely; nothing was written.", label)
	document, err := parseKubeconfigDocument(change.source.data)
	if err != nil {
		return nil, editError(editFileUnsupported, "%s is not YAML the editor can read.", label)
	}
	for _, apply := range change.yaml {
		if err := apply(document); err != nil {
			return nil, editError(editFileChanged, "%s no longer holds what the edit changes.", label)
		}
	}
	out, err := document.bytes()
	if err != nil {
		return nil, unsafe
	}
	got, err := clientcmd.Load(out)
	if err != nil {
		return nil, unsafe // client-go's text may quote the file: never passed on
	}
	want, err := clientcmd.Load(change.source.data)
	if err != nil {
		return nil, unsafe
	}
	for _, apply := range change.config {
		apply(want)
	}
	if !reflect.DeepEqual(comparableConfig(got), comparableConfig(want)) {
		return nil, unsafe
	}
	return out, nil
}

// comparableConfig drops what the YAML does not decide: the legacy kind and
// version, and the difference between an empty and an absent extensions map.
func comparableConfig(config *clientcmdapi.Config) *clientcmdapi.Config {
	c := config.DeepCopy()
	c.Kind, c.APIVersion = "", ""
	if len(c.Extensions) == 0 {
		c.Extensions = nil
	}
	if len(c.Preferences.Extensions) == 0 {
		c.Preferences.Extensions = nil
	}
	for _, context := range c.Contexts {
		if len(context.Extensions) == 0 {
			context.Extensions = nil
		}
	}
	for _, cluster := range c.Clusters {
		if len(cluster.Extensions) == 0 {
			cluster.Extensions = nil
		}
	}
	for _, user := range c.AuthInfos {
		if len(user.Extensions) == 0 {
			user.Extensions = nil
		}
	}
	return c
}

func (e *kubeconfigEditor) undo(editID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.last == nil || e.last.id != editID {
		return editError(editUndoUnavailable, "that edit can no longer be undone.")
	}
	writes := make([]*kubeconfigWrite, 0, len(e.last.files))
	for _, file := range e.last.files {
		label := filepath.Base(file.target)
		current, err := readFileWithin(file.target, kubeconfigViewMaxFileSize)
		if err != nil || fileHash(current) != file.writtenHash {
			return editError(editFileChanged, "%s changed since the edit; it was not undone.", label)
		}
		// The write access an edit checks first: a rename would replace a file
		// made read-only since.
		if err := checkWritable(file.target, label); err != nil {
			return err
		}
		writes = append(writes, &kubeconfigWrite{
			label: label, target: file.target, original: current, hash: fileHash(current),
			result: file.original, mode: file.mode,
		})
	}
	if _, err := writeKubeconfigFiles(writes, e.dir(), e.now()); err != nil {
		return err
	}
	e.last = nil
	return nil
}

func (e *kubeconfigEditor) deleteBackups() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.last = nil
	var failed error
	dir := e.dir()
	for _, name := range backupNames(dir) {
		if err := removeFile(dir, name); err != nil {
			failed = editError(editWriteFailed, "some backups could not be deleted.")
		}
	}
	return failed
}

func newEditID() string {
	var id [8]byte
	_, _ = rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

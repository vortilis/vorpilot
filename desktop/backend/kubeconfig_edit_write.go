// kubeconfig_edit_write.go — how an edit reaches the user's kubeconfig files:
// a backup first, then each file replaced whole and atomically.
//
// A file is replaced by renaming a complete temporary file over it, so a
// reader — Scout's file watcher, kubectl — sees the old file or the new one,
// never half of one (Scout watches through the rename: cluster_watcher.go
// rewatch). The temporary file sits in the target's directory (a rename does
// not cross volumes) under a dot-name the Settings list skips; a link is
// followed and its target written, so the link stays. The target's mode is
// kept. A rename replaces even a read-only file, so write access is checked
// first, the way kubectl's own write would be refused.
//
// The hash of each file is compared again right before its rename, under
// client-go's <file>.lock (kubectl's writes take it): a write by another tool
// in between is not overwritten. When a later file of the same edit fails,
// the files already replaced are put back from the bytes read, if nobody
// wrote them since; one that cannot be is named in the refusal.
//
// Backups: <user config dir>/VorPilot/kubeconfig-backups (0700, files 0600), named
// <UTC time>-<path digest>-<n>-<file name> (never over another), the 20
// newest kept, pruned after the write and never the write's own. They hold
// credentials; Settings shows them and can delete them.
//
// Known limits of replacing by rename: the file gets this user as owner, and
// loses extended attributes, ACLs and other hard links to it.
package backend

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	// kubeconfigBackupsKept is how many backups stay; the oldest go first.
	kubeconfigBackupsKept = 20
	// kubeconfigBackupDirName is the backups' directory under the app config directory.
	kubeconfigBackupDirName = "kubeconfig-backups"
	// staleTempAge is when a temporary file left by a crashed edit is removed.
	staleTempAge = 24 * time.Hour
	tempPattern  = ".vorpilot-*.tmp"
)

// Edit error codes the page acts on.
const (
	editFileChanged     = "file-changed"
	editFileUnsupported = "file-unsupported"
	editFileDuplicated  = "file-duplicated"
	editFileInvalid     = "file-invalid"
	editBusy            = "busy"
	editReadOnly        = "read-only"
	editDirReadOnly     = "directory-read-only"
	editWriteFailed     = "write-failed"
	editNameTaken       = "name-taken"
	editNameInvalid     = "name-invalid"
	editOtherFile       = "other-file"
	editNotFound        = "not-found"
	editUnsafe          = "edit-unsafe"
	editUndoUnavailable = "undo-unavailable"
)

// kubeconfigEditError is an edit's refusal: a code for the page and a
// sentence for the user, never quoting a file.
type kubeconfigEditError struct {
	Code    string
	Message string
}

// Error is "<code>: <message>": Wails hands the page the text only.
func (e *kubeconfigEditError) Error() string { return e.Code + ": " + e.Message }

func editError(code, format string, args ...any) error {
	return &kubeconfigEditError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// kubeconfigWrite is one file of an edit: what was read and what replaces it.
type kubeconfigWrite struct {
	label    string
	target   string // the file itself (a link's target)
	original []byte
	hash     string
	result   []byte
	mode     fs.FileMode
}

// writtenFile is what Undo needs of one replaced file.
type writtenFile struct {
	target      string
	original    []byte
	writtenHash string
	mode        fs.FileMode
}

// kubeconfigBackupDir is where backups go.
func kubeconfigBackupDir() string {
	return filepath.Join(filepath.Dir(appConfigPath()), kubeconfigBackupDirName)
}

// prepareWrite resolves path and checks it can be replaced.
func prepareWrite(path, label string, original, result []byte) (*kubeconfigWrite, error) {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, editError(editFileChanged, "%s is no longer there.", label)
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, editError(editFileChanged, "%s is no longer there.", label)
	}
	if err := checkWritable(target, label); err != nil {
		return nil, err
	}
	return &kubeconfigWrite{
		label: label, target: target, original: original, hash: fileHash(original),
		result: result, mode: info.Mode().Perm(),
	}, nil
}

// checkWritable refuses a file kubectl could not write either: one that does
// not open for writing, or whose directory takes no new file (the temporary).
func checkWritable(target, label string) error {
	file, err := os.OpenFile(target, os.O_WRONLY, 0)
	if err != nil {
		return editError(editReadOnly, "%s cannot be written.", label)
	}
	_ = file.Close()
	if !pathWritable(filepath.Dir(target)) {
		return editError(editDirReadOnly, "the directory of %s cannot be written.", label)
	}
	return nil
}

// writeKubeconfigFiles backs the files up and replaces them in order; on a
// failure the files already replaced are put back. Old backups are pruned
// once the files are replaced, never the ones this write made.
func writeKubeconfigFiles(writes []*kubeconfigWrite, backupDir string, now time.Time) ([]writtenFile, error) {
	made := map[string]bool{}
	for _, w := range writes {
		name, err := writeBackup(backupDir, w.target, w.original, now)
		if err != nil {
			return nil, editError(editWriteFailed, "a backup of %s could not be written.", w.label)
		}
		made[name] = true
	}
	written := make([]writtenFile, 0, len(writes))
	for _, w := range writes {
		if err := replaceChecked(w); err != nil {
			return nil, withRollBack(err, rollBack(written))
		}
		written = append(written, writtenFile{target: w.target, original: w.original, writtenHash: fileHash(w.result), mode: w.mode})
	}
	pruneBackups(backupDir, kubeconfigBackupsKept, made)
	return written, nil
}

// withRollBack adds to a refusal the files the roll back could not put back:
// they hold part of the edit, and there is no Undo of it.
func withRollBack(err error, stuck []string) error {
	var refusal *kubeconfigEditError
	if len(stuck) == 0 || !errors.As(err, &refusal) {
		return err
	}
	return editError(refusal.Code, "%s %s keeps part of the edit (its backup holds the old content).",
		refusal.Message, strings.Join(stuck, " and "))
}

// replaceChecked replaces one file unless it changed since it was read, under
// client-go's lock (<file>.lock, which kubectl takes to write it) so a
// kubectl write cannot slip between the check and the rename.
func replaceChecked(w *kubeconfigWrite) error {
	temp, err := writeTemp(w.target, w.result, w.mode)
	if err != nil {
		return editError(editDirReadOnly, "a temporary file next to %s could not be written.", w.label)
	}
	defer func() { _ = os.Remove(temp) }() // gone after the rename; left only on a failure
	unlock, err := lockKubeconfig(w.target)
	if err != nil {
		return editError(editBusy, "%s is being written by another program (%s.lock); try again.", w.label, filepath.Base(w.target))
	}
	defer unlock()
	current, err := os.ReadFile(w.target)
	if err != nil || fileHash(current) != w.hash {
		return editError(editFileChanged, "%s changed while it was being saved; nothing was written to it.", w.label)
	}
	if err := os.Rename(temp, w.target); err != nil {
		return editError(editWriteFailed, "%s could not be replaced (is it open elsewhere?).", w.label)
	}
	syncDir(filepath.Dir(w.target))
	return nil
}

// lockKubeconfig takes client-go's lock of target: <target>.lock, created
// exclusively (clientcmd lockFile). It returns the unlock.
func lockKubeconfig(target string) (func(), error) {
	lock := target + ".lock"
	file, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	_ = file.Close()
	return func() { _ = os.Remove(lock) }, nil
}

// rollBack puts back files this edit replaced, if nobody wrote them since; it
// returns the names of those it could not put back.
func rollBack(written []writtenFile) []string {
	var stuck []string
	for _, file := range written {
		current, err := os.ReadFile(file.target)
		if err != nil || fileHash(current) != file.writtenHash {
			continue // written by someone else since: theirs now
		}
		temp, err := writeTemp(file.target, file.original, file.mode)
		if err == nil && os.Rename(temp, file.target) == nil {
			continue
		}
		if temp != "" {
			_ = os.Remove(temp)
		}
		stuck = append(stuck, filepath.Base(file.target))
	}
	return stuck
}

// writeTemp writes data to a new temporary file next to target, with mode,
// synced to disk; it removes stale temporaries of crashed edits on the way.
func writeTemp(target string, data []byte, mode fs.FileMode) (string, error) {
	dir := filepath.Dir(target)
	removeStaleTemps(dir)
	file, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return "", err
	}
	name := file.Name()
	_, writeErr := file.Write(data)
	chmodErr := file.Chmod(mode)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, chmodErr, syncErr, closeErr); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// syncDir makes a rename durable where the directory has to be synced for it (Linux).
func syncDir(dir string) {
	if runtime.GOOS != "linux" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// removeStaleTemps removes temporary files of edits that never finished.
func removeStaleTemps(dir string) {
	matches, _ := filepath.Glob(filepath.Join(dir, tempPattern))
	for _, match := range matches {
		if info, err := os.Stat(match); err == nil && time.Since(info.ModTime()) > staleTempAge {
			_ = os.Remove(match)
		}
	}
}

// writeBackup stores data, the content of target before an edit, under a
// name of its own (never over another backup: a numbered suffix when the
// time and file repeat), and returns the name.
func writeBackup(dir, target string, data []byte, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// MkdirAll leaves an existing directory as it was: backups hold credentials.
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	base := fmt.Sprintf("%s-%s", now.UTC().Format("20060102-150405.000"), fileHash([]byte(target))[:8])
	for n := 0; n < 100; n++ {
		name := fmt.Sprintf("%s-%d-%s", base, n, filepath.Base(target))
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, writeErr := file.Write(data)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			_ = os.Remove(file.Name())
			return "", err
		}
		return name, nil
	}
	return "", fs.ErrExist
}

// pruneBackups keeps the newest kept backups (their names start with the
// time), and every backup in keep whatever their number.
func pruneBackups(dir string, kept int, keep map[string]bool) {
	names := backupNames(dir)
	excess := len(names) - kept
	for _, name := range names {
		if excess <= 0 {
			return
		}
		if keep[name] {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
		excess--
	}
}

// removeFile removes dir's entry name.
func removeFile(dir, name string) error {
	return os.Remove(filepath.Join(dir, name))
}

// backupNames lists the backups, oldest first.
func backupNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

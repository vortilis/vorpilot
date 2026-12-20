// kubeconfig_edit_cloud.go — how the add-from-cloud wizard's entries reach a
// kubeconfig file: through the kubeconfig page's editor (one edit, a backup,
// an atomic replace, Undo), into a file that may not be selected yet or may
// not exist.
//
// The edit's files are the selected ones plus the target. A target the
// preview saw missing is created here, under the editor's lock, holding a
// minimal kubeconfig; its expected hash is then that content's, so the
// preview's other hashes still decide. Created by someone else meanwhile, it
// is a changed file and the preview is due again; a failed edit removes the
// file it created if it still holds only the minimal content. Undo of the
// edit leaves that minimal file, not no file.
//
// The page's own edits never reach this: they cannot write arbitrary entries
// (an exec plugin is a command), and entries are YAML nodes, not JSON.
//
// The kubeconfig files also tell which listed clusters are added already: by
// the wizard's marker for the same cluster and identity (any file of the
// list, the target included) — the same cluster through another identity is
// another entry, pinned to that identity — or by the same API address. Both
// are notes: a cluster added before can be written again. Into another file
// it is one more entry, under a name of its own; into the file that holds
// its marked entries, it replaces them.
package backend

import (
	"bytes"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// CloudWriteResult is how a write job ended.
type CloudWriteResult struct {
	// EditID names the edit for Undo; "" when nothing was written.
	EditID string `json:"editId"`
	File   string `json:"file"`
	// Written are the entries written, by cluster key.
	Written []CloudWrittenEntry `json:"written"`
	// NeedsRestart: the app has to restart before the clusters show (the file
	// was not watched since its start).
	NeedsRestart bool `json:"needsRestart"`
	// NotSelected: the entries are written, but the file could not be added
	// to the selection (Settings can, or Undo takes the entries back).
	NotSelected bool `json:"notSelected"`
	// Error is the write's refusal ("" when written).
	Error string `json:"error"`
	// A sync's write (cloud_sync_write.go) also says which entries it gave
	// the cloud's address (Replaced) and deleted (Deleted), by key, and what
	// it left because the files changed since the sync (Skipped).
	Replaced []string           `json:"replaced"`
	Deleted  []string           `json:"deleted"`
	Skipped  []CloudSyncSkipped `json:"skipped"`
}

// CloudWrittenEntry is one cluster's entries as written.
type CloudWrittenEntry struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// withTarget is paths with target appended when it is not there.
func withTarget(paths []string, target string) []string {
	clean := filepath.Clean(target)
	for _, path := range paths {
		if filepath.Clean(path) == clean {
			return paths
		}
	}
	return append(append([]string{}, paths...), target)
}

// addCloudEntries writes entries into target as one edit, creating target
// when the preview (hashes) saw it missing; created says it did (Scout does
// not watch a file it did not see at its start).
func (e *kubeconfigEditor) addCloudEntries(target string, hashes map[string]string, entries []*cloudEntries) (KubeconfigEditResult, bool, error) {
	return e.editCloud(withTarget(e.paths(), target), target, true, hashes, func(set *kubeconfigEditSet) (*editPlan, error) {
		return planAddEntries(set, target, entries)
	})
}

// editCloud makes planner's changes of the files of paths as one edit; when
// create is set and the preview (hashes) saw target missing, target is made
// first, holding a minimal kubeconfig, and created says so.
func (e *kubeconfigEditor) editCloud(paths []string, target string, create bool, hashes map[string]string,
	planner func(*kubeconfigEditSet) (*editPlan, error)) (result KubeconfigEditResult, created bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	expected := make(map[string]string, len(hashes))
	for path, hash := range hashes {
		expected[path] = hash
	}
	if create && expected[target] == "" {
		if err := createMinimalKubeconfig(target); err != nil {
			return KubeconfigEditResult{}, false, err
		}
		created = true
		expected[target] = fileHash([]byte(minimalKubeconfig))
	}
	result, err = e.applyPlanLocked(paths, expected, planner)
	if err != nil && created {
		removeIfMinimal(target)
		return result, false, err
	}
	return result, created, err
}

// createMinimalKubeconfig creates path (it must not exist) holding a minimal
// kubeconfig, private to the user; a missing parent is made private too.
func createMinimalKubeconfig(path string) error {
	label := filepath.Base(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return editError(editDirReadOnly, "the directory of %s could not be made.", label)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return editError(editFileChanged, "%s was created by another program since the preview; review again.", label)
	}
	if err != nil {
		return editError(editWriteFailed, "%s could not be created.", label)
	}
	_, writeErr := file.WriteString(minimalKubeconfig)
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		_ = os.Remove(path)
		return editError(editWriteFailed, "%s could not be created.", label)
	}
	return nil
}

// removeIfMinimal removes path if it holds exactly the minimal kubeconfig.
func removeIfMinimal(path string) {
	if data, err := os.ReadFile(path); err == nil && bytes.Equal(data, []byte(minimalKubeconfig)) {
		_ = os.Remove(path)
	}
}

// planAddEntries appends entries to target. An entry of a cluster the wizard
// wrote into target before for the same identity (its marker) replaces those
// marked entries (cloud_marked.go): they are deleted, and the new ones
// appended. Every name must be free in all the files — but for the deleted
// entries' own — for contexts, clusters and users alike, and within entries.
// A replaced context that is the current context and gets another name is
// followed, as a rename is (planRename).
func planAddEntries(set *kubeconfigEditSet, target string, entries []*cloudEntries) (*editPlan, error) {
	plan := &editPlan{}
	if err := addEntriesTo(plan, set, target, entries); err != nil {
		return nil, err
	}
	return plan, nil
}

// addEntriesTo is planAddEntries into plan, beside the changes it holds.
func addEntriesTo(plan *editPlan, set *kubeconfigEditSet, target string, entries []*cloudEntries) error {
	source := set.source(target)
	if source == nil {
		return editError(editFileChanged, "the target file is not in the edit's list.")
	}
	change := plan.change(source)
	marked := set.markedIn(source)
	replaced := planReplaced(change, marked, entries)
	taken := set.namesInUseBut(source.view.Path, replaced)
	for _, entry := range entries {
		if !validEntryName(entry.name) {
			return editError(editNameInvalid, "%q is not a valid name.", entry.name)
		}
		if taken[entry.name] {
			return editError(editNameTaken, "%q is already used in the kubeconfig files.", entry.name)
		}
		taken[entry.name] = true
		current := set.view.CurrentContext
		if entry.name != current && slices.Contains(marked[entry.key].contexts, current) {
			if err := set.planCurrentContext(plan, entry.name); err != nil {
				return err
			}
		}
	}
	for _, entry := range entries {
		for _, kind := range cloudEntryKinds {
			node := entry.nodes[kind]
			change.yaml = append(change.yaml, func(d *kubeconfigDocument) error {
				d.appendEntry(kind, node)
				return nil
			})
		}
		config, name := entry.config, entry.name
		change.config = append(change.config, func(c *clientcmdapi.Config) {
			c.Clusters[name] = config.Clusters[name].DeepCopy()
			c.AuthInfos[name] = config.AuthInfos[name].DeepCopy()
			c.Contexts[name] = config.Contexts[name].DeepCopy()
		})
	}
	return nil
}

// planReplaced deletes from change the marked entries the new ones replace,
// and returns their names by kind.
func planReplaced(change *fileChange, marked map[string]cloudMarkedNames, entries []*cloudEntries) map[string]map[string]bool {
	replaced := map[string]map[string]bool{kindCluster: {}, kindUser: {}, kindContext: {}}
	for _, entry := range entries {
		for kind, names := range marked[entry.key].replacedBy(entry.name) {
			for _, name := range names {
				deleteFrom(change, kind, name)
				replaced[kind][name] = true
			}
		}
	}
	return replaced
}

// namesInUse are the context, cluster and user names any file defines.
func (set *kubeconfigEditSet) namesInUse() map[string]bool {
	return set.namesInUseBut("", nil)
}

// namesInUseBut is namesInUse without the entries of file the edit deletes
// (by kind, then name).
func (set *kubeconfigEditSet) namesInUseBut(file string, deleted map[string]map[string]bool) map[string]bool {
	names := map[string]bool{}
	set.eachName(func(kind, name, from string) {
		if from != file || !deleted[kind][name] {
			names[name] = true
		}
	})
	return names
}

// namesByFile are the names each file defines, by path.
func (set *kubeconfigEditSet) namesByFile() map[string]map[string]bool {
	byFile := map[string]map[string]bool{}
	set.eachName(func(_, name, file string) {
		if byFile[file] == nil {
			byFile[file] = map[string]bool{}
		}
		byFile[file][name] = true
	})
	return byFile
}

// eachName calls fn with every context, cluster and user definition of the files.
func (set *kubeconfigEditSet) eachName(fn func(kind, name, file string)) {
	for _, c := range set.view.Contexts {
		fn(kindContext, c.Name, c.File)
	}
	for _, c := range set.view.Clusters {
		fn(kindCluster, c.Name, c.File)
	}
	for _, u := range set.view.Users {
		fn(kindUser, u.Name, u.File)
	}
}

// cloudKnown is what the kubeconfig files say of clusters already added.
type cloudKnown struct {
	markers map[string]bool // cloudClusterKey of marked entries: provider, identity, cluster
	// marked are the marked entries (cloud_marked.go), by file, then by cluster key.
	marked  map[string]map[string]cloudMarkedNames
	servers map[string]bool // normalised API addresses
	names   map[string]bool // every context, cluster and user name
	// fileNames are the names each file defines, by path.
	fileNames map[string]map[string]bool
	hashes    map[string]string
	exists    map[string]bool // by path
}

// definedElsewhere reports a file other than path defining name.
func (k cloudKnown) definedElsewhere(name, path string) bool {
	clean := filepath.Clean(path)
	for file, names := range k.fileNames {
		if filepath.Clean(file) != clean && names[name] {
			return true
		}
	}
	return false
}

// markedIn are the marked entries of the file at path, by cluster key.
func (k cloudKnown) markedIn(path string) map[string]cloudMarkedNames {
	clean := filepath.Clean(path)
	for file, marked := range k.marked {
		if filepath.Clean(file) == clean {
			return marked
		}
	}
	return nil
}

// readCloudKnown reads paths for cloudKnown.
func readCloudKnown(paths []string) cloudKnown {
	return knownOf(readKubeconfigEditSet(paths, kubeconfigEdits.now()))
}

// knownOf is cloudKnown of the files of set.
func knownOf(set *kubeconfigEditSet) cloudKnown {
	known := cloudKnown{
		markers: map[string]bool{}, marked: map[string]map[string]cloudMarkedNames{}, servers: map[string]bool{},
		names: set.namesInUse(), fileNames: set.namesByFile(), hashes: map[string]string{}, exists: map[string]bool{},
	}
	for _, source := range set.sources {
		known.hashes[source.view.Path] = source.view.Hash
		known.exists[source.view.Path] = source.view.Exists
		if source.config == nil {
			continue
		}
		marked := set.markedIn(source)
		known.marked[source.view.Path] = marked
		for key := range marked {
			known.markers[key] = true
		}
		for _, cluster := range source.config.Clusters {
			if server := normalizeServerURL(cluster.Server); server != "" {
				known.servers[server] = true
			}
		}
	}
	return known
}

// added tells whether c is in the files already: "marker" (the wizard wrote
// it for c's identity), "server" (an entry has its address) or "".
func (k cloudKnown) added(c CloudCluster) string {
	switch {
	case c.ID != "" && k.markers[cloudClusterKey(c.Provider, c.Identity, c.ID)]:
		return "marker"
	case c.Server != "" && k.servers[normalizeServerURL(c.Server)]:
		return "server"
	}
	return ""
}

// normalizeServerURL is an API address as scheme://host:port/path, lower
// case, the scheme's default port spelled out (AKS writes :443, its listing
// does not); "" for no address.
func normalizeServerURL(server string) string {
	server = strings.TrimSpace(server)
	if server == "" {
		return ""
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return strings.ToLower(server)
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[scheme]
	}
	return scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port + strings.TrimRight(u.EscapedPath(), "/")
}

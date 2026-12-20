// kubeconfig_edit_delete.go — what deleting a selection of the kubeconfig
// page does, worked out once for the dialog's preview and again, on the files
// as they are then, for the edit itself.
//
// The selection (one row or many) is deleted with what hangs on it, while
// what others still need stays:
//   - the selected entries, wherever they are;
//   - the contexts in effect that use a selected cluster or user;
//   - when asked (deleteUnused), the cluster and user of each deleted context
//     defined in effect in that context's own file;
//   - a cluster or user in effect that a remaining context still uses is
//     kept, with the reason — the contexts in effect after the deletion are
//     worked out the way client-go merges, an overridden context taking
//     effect included;
//   - an overridden definition (selected) is deleted as is: nothing uses it.
//
// The preview also names the overridden definitions that take effect once
// the ones in effect go.
package backend

import (
	"fmt"
	"sort"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// opDeleteEntries deletes a selection (request Entries).
const opDeleteEntries = "delete-entries"

// KubeconfigEntryRef names one definition.
type KubeconfigEntryRef struct {
	Kind string `json:"kind"` // context, cluster or user
	Name string `json:"name"`
	File string `json:"file"`
}

// KubeconfigKeptEntry is an entry a deletion leaves, and why.
type KubeconfigKeptEntry struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	File   string `json:"file"`
	Reason string `json:"reason"`
}

// KubeconfigDeletePreview is what deleting a selection does.
type KubeconfigDeletePreview struct {
	Deleted []KubeconfigEntryRef  `json:"deleted"`
	Kept    []KubeconfigKeptEntry `json:"kept"`
	// Revealed are overridden definitions that take effect.
	Revealed []KubeconfigEntryRef `json:"revealed"`
}

// entryDefinition is one definition of the model, of any kind.
type entryDefinition struct {
	ref        KubeconfigEntryRef
	id         string
	shadowedBy string
	order      int
	// cluster and user ids a context in effect resolves to, and its names of them.
	clusterID, userID     string
	clusterName, userName string
}

// definitions lists every definition of the model.
func (set *kubeconfigEditSet) definitions() []entryDefinition {
	orders := map[string]int{}
	for _, file := range set.view.Files {
		orders[file.Path] = file.Order
	}
	var all []entryDefinition
	for _, c := range set.view.Contexts {
		all = append(all, entryDefinition{
			ref: KubeconfigEntryRef{kindContext, c.Name, c.File}, id: c.ID, shadowedBy: c.ShadowedBy, order: orders[c.File],
			clusterID: c.ClusterID, userID: c.UserID, clusterName: c.Cluster, userName: c.User,
		})
	}
	for _, c := range set.view.Clusters {
		all = append(all, entryDefinition{ref: KubeconfigEntryRef{kindCluster, c.Name, c.File}, id: c.ID, shadowedBy: c.ShadowedBy, order: orders[c.File]})
	}
	for _, u := range set.view.Users {
		all = append(all, entryDefinition{ref: KubeconfigEntryRef{kindUser, u.Name, u.File}, id: u.ID, shadowedBy: u.ShadowedBy, order: orders[u.File]})
	}
	return all
}

// deletion is a worked-out deletion.
type deletion struct {
	deleted  map[KubeconfigEntryRef]bool
	preview  KubeconfigDeletePreview
	contexts []entryDefinition // the deleted contexts in effect
}

// deleteSelection works out what deleting entries does.
func (set *kubeconfigEditSet) deleteSelection(entries []KubeconfigEntryRef, deleteUnused bool) (*deletion, error) {
	if len(entries) == 0 {
		return nil, editError(editNotFound, "nothing is selected.")
	}
	all := set.definitions()
	byRef := map[KubeconfigEntryRef]entryDefinition{}
	for _, definition := range all {
		byRef[definition.ref] = definition
	}
	d := &deletion{deleted: map[KubeconfigEntryRef]bool{}}
	candidates := map[KubeconfigEntryRef]bool{}
	for _, entry := range entries {
		definition, ok := byRef[entry]
		if !ok {
			return nil, editError(editFileChanged, "%s %q is no longer in that file.", entry.Kind, entry.Name)
		}
		d.take(definition, all, candidates)
	}
	for ref := range d.deleted {
		if c := byRef[ref]; ref.Kind == kindContext && c.shadowedBy == "" {
			d.contexts = append(d.contexts, c)
		}
	}
	if deleteUnused {
		d.addContextTargets(all, candidates)
	}
	d.keepUsed(set, candidates)
	d.reveal(all)
	d.sortPreview()
	return d, nil
}

// take takes one selected definition: a context or an overridden entry is
// deleted as is; a cluster or user in effect becomes a candidate, and the
// contexts in effect using it are deleted.
func (d *deletion) take(definition entryDefinition, all []entryDefinition, candidates map[KubeconfigEntryRef]bool) {
	if definition.ref.Kind == kindContext || definition.shadowedBy != "" {
		d.deleted[definition.ref] = true
		return
	}
	candidates[definition.ref] = true
	for _, c := range all {
		if c.ref.Kind == kindContext && c.shadowedBy == "" && (c.clusterID == definition.id || c.userID == definition.id) {
			d.deleted[c.ref] = true
		}
	}
}

// addContextTargets makes each deleted context's cluster and user of the
// same file candidates.
func (d *deletion) addContextTargets(all []entryDefinition, candidates map[KubeconfigEntryRef]bool) {
	byID := map[string]entryDefinition{}
	for _, definition := range all {
		byID[definition.id] = definition
	}
	for _, c := range d.contexts {
		for _, id := range []string{c.clusterID, c.userID} {
			if target, ok := byID[id]; ok && target.ref.File == c.ref.File {
				candidates[target.ref] = true
			}
		}
	}
}

// keepUsed deletes the candidate clusters and users no remaining context in
// effect uses, and keeps the others with the reason.
func (d *deletion) keepUsed(set *kubeconfigEditSet, candidates map[KubeconfigEntryRef]bool) {
	remaining := set.contextsInEffectAfter(d.deleted)
	for ref := range candidates {
		if user := usingContext(remaining, ref); user != "" {
			d.preview.Kept = append(d.preview.Kept, KubeconfigKeptEntry{
				Kind: ref.Kind, Name: ref.Name, File: ref.File, Reason: fmt.Sprintf("used by context %q", user),
			})
			continue
		}
		d.deleted[ref] = true
	}
	for ref := range d.deleted {
		d.preview.Deleted = append(d.preview.Deleted, ref)
	}
}

// reveal names the overridden definitions that take effect.
func (d *deletion) reveal(all []entryDefinition) {
	for _, gone := range all {
		if !d.deleted[gone.ref] || gone.shadowedBy != "" {
			continue
		}
		var next *entryDefinition
		for i := range all {
			twin := &all[i]
			if twin.ref.Kind == gone.ref.Kind && twin.ref.Name == gone.ref.Name && twin.shadowedBy == gone.ref.File &&
				!d.deleted[twin.ref] && (next == nil || twin.order < next.order) {
				next = twin
			}
		}
		if next != nil {
			d.preview.Revealed = append(d.preview.Revealed, next.ref)
		}
	}
}

// sortPreview orders the preview by file, kind and name, so it reads the same each time.
func (d *deletion) sortPreview() {
	less := func(a, b KubeconfigEntryRef) bool {
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	}
	sort.Slice(d.preview.Deleted, func(i, j int) bool { return less(d.preview.Deleted[i], d.preview.Deleted[j]) })
	sort.Slice(d.preview.Revealed, func(i, j int) bool { return less(d.preview.Revealed[i], d.preview.Revealed[j]) })
	sort.Slice(d.preview.Kept, func(i, j int) bool {
		a, b := d.preview.Kept[i], d.preview.Kept[j]
		return less(KubeconfigEntryRef{a.Kind, a.Name, a.File}, KubeconfigEntryRef{b.Kind, b.Name, b.File})
	})
	if d.preview.Deleted == nil {
		d.preview.Deleted = []KubeconfigEntryRef{} // a sync's deletion may keep every candidate
	}
	if d.preview.Kept == nil {
		d.preview.Kept = []KubeconfigKeptEntry{}
	}
	if d.preview.Revealed == nil {
		d.preview.Revealed = []KubeconfigEntryRef{}
	}
}

// contextsInEffectAfter merges the files' contexts as client-go would once
// the deleted contexts are gone: an overridden one may take effect.
func (set *kubeconfigEditSet) contextsInEffectAfter(deleted map[KubeconfigEntryRef]bool) map[string]*clientcmdapi.Context {
	inEffect := map[string]*clientcmdapi.Context{}
	for _, source := range set.sources {
		if source.config == nil {
			continue
		}
		for _, name := range sortedKeys(source.config.Contexts) {
			if deleted[KubeconfigEntryRef{kindContext, name, source.view.Path}] {
				continue
			}
			if _, taken := inEffect[name]; !taken {
				inEffect[name] = source.config.Contexts[name]
			}
		}
	}
	return inEffect
}

// usingContext names a context in contexts that uses ref (a cluster or user), "" for none.
func usingContext(contexts map[string]*clientcmdapi.Context, ref KubeconfigEntryRef) string {
	for _, name := range sortedKeys(contexts) {
		c := contexts[name]
		if (ref.Kind == kindCluster && c.Cluster == ref.Name) || (ref.Kind == kindUser && c.AuthInfo == ref.Name) {
			return name
		}
	}
	return ""
}

// planDeleteEntries turns a worked-out deletion into each file's deletions.
func planDeleteEntries(set *kubeconfigEditSet, req KubeconfigEditRequest) (*editPlan, error) {
	d, err := set.deleteSelection(req.Entries, req.DeleteUnused)
	if err != nil {
		return nil, err
	}
	plan := &editPlan{}
	for _, ref := range d.preview.Deleted {
		source := set.source(ref.File)
		if source == nil {
			return nil, editError(editFileChanged, "a file of the selection is no longer listed.")
		}
		deleteFrom(plan.change(source), ref.Kind, ref.Name)
	}
	return plan, nil
}

// PreviewKubeconfigDelete tells what deleting req.Entries would do, refusing
// when a file it touches cannot be edited.
func (b *ScoutBackend) PreviewKubeconfigDelete(req KubeconfigEditRequest) (KubeconfigDeletePreview, error) {
	return kubeconfigEdits.previewDelete(req)
}

func (e *kubeconfigEditor) previewDelete(req KubeconfigEditRequest) (KubeconfigDeletePreview, error) {
	set := readKubeconfigEditSet(e.paths(), e.now())
	// The page's files, as the delete itself will check them: a preview of
	// other files would not be what is written.
	if err := set.checkHashes(req.Hashes); err != nil {
		return KubeconfigDeletePreview{}, err
	}
	d, err := set.deleteSelection(req.Entries, req.DeleteUnused)
	if err != nil {
		return KubeconfigDeletePreview{}, err
	}
	checked := map[string]bool{}
	for _, ref := range d.preview.Deleted {
		if checked[ref.File] {
			continue
		}
		checked[ref.File] = true
		source := set.source(ref.File)
		if source == nil {
			return KubeconfigDeletePreview{}, editError(editFileChanged, "a file of the selection is no longer listed.")
		}
		if err := set.editable(source); err != nil {
			return KubeconfigDeletePreview{}, err
		}
	}
	return d.preview, nil
}

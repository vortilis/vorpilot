// cloud_sync_write.go — the write of what a sync found, as the person chose:
// new clusters added (their entries written by the cloud's CLI, as the
// wizard's are), changed entries given the address and CA the CLI wrote
// (replace-cluster, kubeconfig_edit_sync.go), gone entries deleted — all in
// one edit, one Undo.
//
// The request names entries by their marker's key, never by name, and only
// ones the sync found so. The preview and the write each read the files as
// they are then and find the entries by their markers again: an entry no
// longer there, or whose copies (files, address, CA) differ from what the
// sync saw, was changed by someone else since, and is left alone, said in the
// result; so is a new cluster that a file now holds. A new cluster whose
// entry the CLI could not write is left out, on its unit; it stops neither
// the replacing nor the deleting. The edit is checked against the hashes the
// preview read, every file the sync read included.
package backend

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
)

// CloudSyncRequest is what of a sync's finding to write.
type CloudSyncRequest struct {
	// JobID is the sync job.
	JobID string `json:"jobId"`
	// Add are keys of new clusters (CloudCluster.Key); Replace and Delete
	// keys of changed and gone entries (CloudSyncEntry.Key).
	Add     []string `json:"add"`
	Replace []string `json:"replace"`
	Delete  []string `json:"delete"`
	// Names are the names chosen for added clusters, by key.
	Names map[string]string `json:"names"`
	// NameTemplates are the name templates by cloud ("" or absent: the default).
	NameTemplates map[string]string `json:"nameTemplates"`
	// Target is where added clusters go: "own" or "default".
	Target string `json:"target"`
	// Consent are the keys of added clusters whose entries may hold a secret.
	Consent []string `json:"consent"`
	// Hashes are the preview's (writes only).
	Hashes map[string]string `json:"hashes"`
}

// CloudSyncPreview is what writing a sync's choice would do.
type CloudSyncPreview struct {
	// File is where added clusters go ("" when none is added).
	File         string              `json:"file"`
	Exists       bool                `json:"exists"`
	NeedsRestart bool                `json:"needsRestart"`
	Entries      []CloudPlannedEntry `json:"entries"`
	// Replaced are the changed entries as they will be.
	Replaced []CloudSyncEntry      `json:"replaced"`
	Deleted  []KubeconfigEntryRef  `json:"deleted"`
	Kept     []KubeconfigKeptEntry `json:"kept"`
	Revealed []KubeconfigEntryRef  `json:"revealed"`
	Skipped  []CloudSyncSkipped    `json:"skipped"`
	Hashes   map[string]string     `json:"hashes"`
	// CurrentContext is kubectl's current context in the files as they are:
	// the page warns when a deleted context is it.
	CurrentContext string `json:"currentContext"`
}

// CloudSyncSkipped is a chosen entry or cluster the write leaves, and why.
type CloudSyncSkipped struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Refusals of a sync's write.
var (
	errCloudSyncRunning = &cloudError{Class: "sync-running", Message: "the sync is still running"}
	errCloudNothingLeft = &cloudError{
		Class:   "nothing-left",
		Message: "nothing is left to write: what was chosen changed in the files since the sync, or its entries could not be prepared",
	}
)

// syncState is the state of the finished sync jobID, and its clusters: the
// active job's, or the kept ones of the sync a write replaced.
func (s *cloudService) syncState(jobID string) (*cloudSync, []CloudCluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.discovered; d != nil && d.jobID == jobID && d.sync != nil {
		return d.sync, d.clusters, nil
	}
	if s.job == nil || s.job.id != jobID || s.job.kind != cloudJobSync || s.syncRun == nil {
		return nil, nil, errCloudNoJob
	}
	snapshot := s.job.snapshot()
	if snapshot.State == cloudJobRunning || snapshot.Sync == nil {
		return nil, nil, errCloudSyncRunning
	}
	return s.syncRun, snapshot.Clusters, nil
}

// cloudSyncEdit is a sync's edit: what to replace, delete and add, decided
// anew on the files as they are (plan); it says what it did and left.
type cloudSyncEdit struct {
	y         *cloudSync
	confirmed map[string]cloudSyncConfirm
	replace   []string
	delete    []string
	// added are the clusters to add, in order; entries their prepared
	// entries, by key (none in a preview).
	added   []CloudCluster
	entries map[string]*cloudEntries
	target  string

	// What plan did and left.
	replaced, deleted []string
	written           []*cloudEntries
	skipped           []CloudSyncSkipped
	deletion          *KubeconfigDeletePreview
}

// syncEdit checks req against the finding of its sync and makes its edit.
func (s *cloudService) syncEdit(req CloudSyncRequest) (*cloudSyncEdit, error) {
	y, clusters, err := s.syncState(req.JobID)
	if err != nil {
		return nil, err
	}
	found, confirmed := y.finding()
	if found == nil || len(req.Add)+len(req.Replace)+len(req.Delete) == 0 {
		return nil, errCloudRequest
	}
	keysOf := func(entries []CloudSyncEntry) []string {
		keys := make([]string, len(entries))
		for i, e := range entries {
			keys[i] = e.Key
		}
		return keys
	}
	for _, check := range []struct{ chosen, allowed []string }{
		{req.Add, found.New}, {req.Replace, keysOf(found.Changed)}, {req.Delete, keysOf(found.Gone)},
	} {
		if !chosenOf(check.chosen, check.allowed) {
			return nil, errCloudRequest
		}
	}
	edit := &cloudSyncEdit{y: y, confirmed: confirmed, replace: req.Replace, delete: req.Delete}
	if len(req.Add) == 0 {
		return edit, nil
	}
	if edit.target = cloudTargetPath(req.Target); edit.target == "" {
		return nil, errCloudRequest
	}
	byKey := map[string]CloudCluster{}
	for _, c := range clusters {
		byKey[c.Key] = c
	}
	for _, key := range req.Add {
		edit.added = append(edit.added, byKey[key])
	}
	return edit, nil
}

// chosenOf reports chosen naming each of allowed at most once, and nothing else.
func chosenOf(chosen, allowed []string) bool {
	seen := map[string]bool{}
	for _, key := range chosen {
		if seen[key] || !slices.Contains(allowed, key) {
			return false
		}
		seen[key] = true
	}
	return true
}

// nameTemplates makes the default name of a cluster by its cloud's template.
func nameTemplates(templates map[string]string, clusters []CloudCluster) (func(CloudCluster) string, error) {
	parsed := map[string]cloudNameTemplate{}
	for _, c := range clusters {
		if _, done := parsed[c.Provider]; done {
			continue
		}
		template, err := parseCloudNameTemplate(templates[c.Provider])
		if err != nil {
			return nil, err
		}
		parsed[c.Provider] = template
	}
	return func(c CloudCluster) string { return parsed[c.Provider].name(c) }, nil
}

// previewSync tells what writing req would do.
func (s *cloudService) previewSync(req CloudSyncRequest) (CloudSyncPreview, error) {
	edit, err := s.syncEdit(req)
	if err != nil {
		return CloudSyncPreview{}, err
	}
	byTemplate, err := nameTemplates(req.NameTemplates, edit.added)
	if err != nil {
		return CloudSyncPreview{}, err
	}
	set := readKubeconfigEditSet(s.knownPaths(), kubeconfigEdits.now())
	plan, err := edit.plan(set)
	if err != nil {
		return CloudSyncPreview{}, err
	}
	for _, change := range plan.changes {
		if err := set.editable(change.source); err != nil {
			return CloudSyncPreview{}, err
		}
	}
	known := knownOf(set)
	preview := CloudSyncPreview{
		Entries: []CloudPlannedEntry{}, Replaced: edit.replacedEntries(set), Deleted: []KubeconfigEntryRef{},
		Kept: []KubeconfigKeptEntry{}, Revealed: []KubeconfigEntryRef{}, Skipped: edit.skippedOrNone(), Hashes: known.hashes,
		CurrentContext: set.view.CurrentContext,
	}
	if edit.deletion != nil {
		preview.Deleted, preview.Kept, preview.Revealed = edit.deletion.Deleted, edit.deletion.Kept, edit.deletion.Revealed
	}
	if adding := edit.stillNew(set); len(adding) > 0 {
		preview.File, preview.Exists = edit.target, known.exists[edit.target]
		if preview.Exists && known.hashes[edit.target] == "" {
			return CloudSyncPreview{}, errCloudTargetUnreadable
		}
		preview.Entries = planCloudNames(adding, req.Names, byTemplate, known, edit.target)
		preview.NeedsRestart = !watchedAtStart(edit.target) || !preview.Exists
	}
	return preview, nil
}

// startSyncWrite starts the job writing req; it returns the job's id.
func (s *cloudService) startSyncWrite(req CloudSyncRequest) (string, error) {
	edit, err := s.syncEdit(req)
	if err != nil {
		return "", err
	}
	if req.Hashes == nil {
		return "", errCloudNoPreview
	}
	// Only the clusters the files still lack are named and asked of their
	// CLI, as the preview showed; the edit reports the rest skipped.
	prepare := edit.stillNew(readKubeconfigEditSet(s.knownPaths(), kubeconfigEdits.now()))
	byTemplate, err := nameTemplates(req.NameTemplates, prepare)
	if err != nil {
		return "", err
	}
	planned := planCloudNames(prepare, req.Names, byTemplate, s.readKnown(), edit.target)
	for _, entry := range planned {
		if entry.Problem != "" {
			return "", &cloudError{Class: entry.Problem, Message: fmt.Sprintf("%q cannot be written: %s", entry.Name, cloudProblemText[entry.Problem])}
		}
	}
	job, dir, err := s.installJob(cloudJobSyncWrite, "", cloudProcessLimit, req.JobID)
	if err != nil {
		return "", err
	}
	job.addClusters(prepare)
	calls := map[string]cloudCaller{}
	for _, c := range prepare {
		if calls[c.Provider] == nil {
			calls[c.Provider] = s.caller(c.Provider, filepath.Join(dir, c.Provider+".kubeconfig"))
		}
	}
	w := s.newCloudWrite(job, dir, edit.target, req.Hashes, len(prepare), func(provider string) (cloudProvider, cloudCaller) {
		return s.providers[provider], calls[provider]
	})
	w.apply = func(entries []*cloudEntries) (*CloudWriteResult, error) {
		return s.applySync(edit, entries, req.Hashes)
	}
	w.addUnits(prepare, planned, consentSet(req.Consent))
	return job.id, nil
}

// applySync makes edit, with the entries prepared, as one edit; the target
// joins the selection when clusters were added.
func (s *cloudService) applySync(edit *cloudSyncEdit, entries []*cloudEntries, hashes map[string]string) (*CloudWriteResult, error) {
	edit.entries = map[string]*cloudEntries{}
	for _, e := range entries {
		edit.entries[e.key] = e
	}
	result := &CloudWriteResult{File: edit.target, Written: []CloudWrittenEntry{}}
	done, created, err := s.editor.editCloud(s.knownPaths(), edit.target, len(entries) > 0, hashes, func(set *kubeconfigEditSet) (*editPlan, error) {
		plan, err := edit.plan(set)
		if err == nil && len(plan.changes) == 0 {
			return nil, errCloudNothingLeft
		}
		return plan, err
	})
	result.Skipped = edit.skippedOrNone()
	if err != nil {
		result.Error = err.Error()
		return result, err
	}
	if created && len(edit.written) == 0 {
		// Made for clusters a file came to hold meanwhile: nothing went in.
		removeIfMinimal(edit.target)
	}
	result.EditID, result.Replaced, result.Deleted = done.EditID, edit.replaced, edit.deleted
	result.Written = writtenEntries(edit.written)
	if len(edit.written) > 0 {
		result.NeedsRestart = created || !watchedAtStart(edit.target)
		if err := selectKubeconfigTarget(edit.target); err != nil {
			result.NotSelected = true
		}
	}
	return result, nil
}

// plan decides the edit on set: each changed entry still as the sync saw it
// gets the CLI's address, each gone one is deleted, each new cluster still
// not in the files and prepared is added; the rest is skipped.
func (e *cloudSyncEdit) plan(set *kubeconfigEditSet) (*editPlan, error) {
	e.replaced, e.deleted, e.written, e.skipped, e.deletion = nil, nil, nil, nil, nil
	now, _ := set.syncEntities()
	plan := &editPlan{}
	e.planReplace(plan, set, now)
	if err := e.planDelete(plan, set, now); err != nil {
		return nil, err
	}
	var adding []*cloudEntries
	for _, c := range e.stillNew(set) {
		if entry := e.entries[c.Key]; entry != nil {
			adding = append(adding, entry)
		}
	}
	if len(adding) > 0 {
		if err := addEntriesTo(plan, set, e.target, adding); err != nil {
			return nil, err
		}
		e.written = adding
	}
	return plan, nil
}

// planReplace gives every marked cluster of each changed entry still as the
// sync saw it the address and CA the CLI wrote.
func (e *cloudSyncEdit) planReplace(plan *editPlan, set *kubeconfigEditSet, now map[string]*cloudSyncEntity) {
	for _, key := range e.replace {
		current, ok := e.current(now, key)
		if !ok {
			continue
		}
		confirmed := e.confirmed[key]
		for _, copy := range current.copies {
			for _, name := range copy.names.clusters {
				planReplaceCluster(plan.change(set.source(copy.file)), name, confirmed.server, confirmed.ca)
			}
		}
		e.replaced = append(e.replaced, key)
	}
}

// planDelete deletes each gone entry still as the sync saw it: its marked
// contexts, and its marked clusters and users that nothing else uses. An
// entry counts as deleted when some of its entries go (all may be kept).
func (e *cloudSyncEdit) planDelete(plan *editPlan, set *kubeconfigEditSet, now map[string]*cloudSyncEntity) error {
	var contexts, candidates []KubeconfigEntryRef
	refsOf := map[string][]KubeconfigEntryRef{}
	var keys []string
	for _, key := range e.delete {
		current, ok := e.current(now, key)
		if !ok {
			continue
		}
		for _, copy := range current.copies {
			own := entryRefs(kindContext, copy.names.contexts, copy.file)
			contexts = append(contexts, own...)
			refsOf[key] = append(refsOf[key], own...)
			for _, refs := range [][]KubeconfigEntryRef{
				entryRefs(kindCluster, copy.names.clusters, copy.file), entryRefs(kindUser, copy.names.users, copy.file),
			} {
				candidates = append(candidates, refs...)
				refsOf[key] = append(refsOf[key], refs...)
			}
		}
		keys = append(keys, key)
	}
	if len(contexts)+len(candidates) == 0 {
		return nil
	}
	d, err := set.deleteMarked(contexts, candidates)
	if err != nil {
		return err
	}
	for _, ref := range d.preview.Deleted {
		deleteFrom(plan.change(set.source(ref.File)), ref.Kind, ref.Name)
	}
	for _, key := range keys {
		if slices.ContainsFunc(refsOf[key], func(ref KubeconfigEntryRef) bool { return slices.Contains(d.preview.Deleted, ref) }) {
			e.deleted = append(e.deleted, key)
		}
	}
	e.deletion = &d.preview
	return nil
}

// entryRefs names kind's entries names of file.
func entryRefs(kind string, names []string, file string) []KubeconfigEntryRef {
	refs := make([]KubeconfigEntryRef, len(names))
	for i, name := range names {
		refs[i] = KubeconfigEntryRef{Kind: kind, Name: name, File: file}
	}
	return refs
}

// current is the entity key as set holds it, when it is as the sync saw it;
// otherwise it is skipped, with the reason.
func (e *cloudSyncEdit) current(now map[string]*cloudSyncEntity, key string) (*cloudSyncEntity, bool) {
	current, then := now[key], e.y.entities[key]
	reason := ""
	switch {
	case current == nil:
		reason = "it is no longer in the files"
	case then == nil || !sameCopies(then.copies, current.copies):
		reason = "it changed in the files since the sync"
	default:
		return current, true
	}
	name := ""
	if then != nil {
		name = syncEntry(then).Name
	}
	e.skipped = append(e.skipped, CloudSyncSkipped{Key: key, Name: name, Reason: reason})
	return nil, false
}

// stillNew are the clusters to add that set does not hold yet (by marker or
// address); the others are skipped.
func (e *cloudSyncEdit) stillNew(set *kubeconfigEditSet) []CloudCluster {
	if len(e.added) == 0 {
		return nil
	}
	now, _ := set.syncEntities()
	marked := map[string]bool{}
	for _, entity := range now {
		marked[entity.marker.Provider+"\x00"+entity.marker.Cluster] = true
	}
	servers := knownOf(set).servers
	var out []CloudCluster
	for _, c := range e.added {
		if marked[c.Provider+"\x00"+c.ID] || (c.Server != "" && servers[normalizeServerURL(c.Server)]) {
			if !slices.ContainsFunc(e.skipped, func(s CloudSyncSkipped) bool { return s.Key == c.Key }) {
				e.skipped = append(e.skipped, CloudSyncSkipped{Key: c.Key, Name: c.Name, Reason: "a file holds it now"})
			}
			continue
		}
		out = append(out, c)
	}
	return out
}

// replacedEntries are the entries plan replaces, as they will be.
func (e *cloudSyncEdit) replacedEntries(set *kubeconfigEditSet) []CloudSyncEntry {
	now, _ := set.syncEntities()
	out := []CloudSyncEntry{}
	for _, key := range e.replaced {
		entry := syncEntry(now[key])
		entry.NewServer, entry.CAChanged = e.confirmed[key].server, caChanged(now[key], e.confirmed[key].ca)
		out = append(out, entry)
	}
	return out
}

func (e *cloudSyncEdit) skippedOrNone() []CloudSyncSkipped {
	if e.skipped == nil {
		return []CloudSyncSkipped{}
	}
	return e.skipped
}

// sameCopies reports a and b holding the same files, addresses and CAs, in
// order: the entity as a sync saw it is the entity as it is.
func sameCopies(a, b []cloudSyncCopy) bool {
	return slices.EqualFunc(a, b, func(x, y cloudSyncCopy) bool {
		return samePath(x.file, y.file) && x.server == y.server && bytes.Equal(x.ca, y.ca)
	})
}

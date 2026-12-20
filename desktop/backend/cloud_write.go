// cloud_write.go — the add-from-cloud wizard's write: the preview (each
// cluster's name, the file, what it holds already, whether the app must
// restart) and the job that has the cloud's CLI write each cluster's entry,
// prepares the entries and adds them to the file in one edit.
//
// The clusters come from a finished discovery (cloudService.discoveredClusters:
// still there after a refused write, so the preview can be run again).
// Names are the ones the person chose, kept first, then the defaults (by the
// request's name template, cloud_names.go) made unique against every name in
// the files the wizard knows and in the batch; a chosen name that is taken or
// invalid, or a template that is, stops the write. A cluster the wizard wrote
// before for the same identity can be written again: into another file as one
// more entry, into the file holding its marked entries in their place (their
// name is its default, and no other cluster of the batch takes it; a cluster
// or user another context uses is kept, cloud_marked.go). The edit is checked
// against the hashes the preview read, so a file changed in between is not
// overwritten. A cluster whose entry fails is reported on its unit and left
// out; the others are written together. A cluster whose entry would hold a
// secret is not even asked for one without the person's consent, and the
// prepared entries are dropped once written. An entry whose plugin is named
// by a path with a version in it is written, with a notice on its unit. The
// write job's snapshot lists the clusters it writes and names its discovery,
// so the page shows the write without the discovery at hand. A cluster not
// ready is refused.
package backend

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// errCloudTargetUnreadable: the target file is there but cannot be read.
var errCloudTargetUnreadable = &cloudError{
	Class: "target-unreadable", Message: "the target file is there but cannot be read; fix it or choose the other one",
}

// CloudWriteRequest is what to write, and where.
type CloudWriteRequest struct {
	// JobID is the discovery job the clusters come from.
	JobID    string   `json:"jobId"`
	Clusters []string `json:"clusters"` // keys, in the order to write
	// Names are the names the person chose, by key ("" or absent: the default).
	Names map[string]string `json:"names"`
	// NameTemplate makes the default names (cloud_names.go); "" is the default one.
	NameTemplate string `json:"nameTemplate"`
	// Target is "own" (the wizard's file) or "default" (~/.kube/config).
	Target string `json:"target"`
	// Consent are the keys whose entries may hold a secret.
	Consent []string `json:"consent"`
	// Hashes are the preview's (writes only).
	Hashes map[string]string `json:"hashes"`
}

// CloudWritePreview is what a write would do.
type CloudWritePreview struct {
	File    string              `json:"file"`
	Exists  bool                `json:"exists"`
	Entries []CloudPlannedEntry `json:"entries"`
	// Hashes go back with the write: a file changed since is not overwritten.
	Hashes       map[string]string `json:"hashes"`
	NeedsRestart bool              `json:"needsRestart"`
}

// CloudPlannedEntry is one cluster's entries as the write would name them.
type CloudPlannedEntry struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// Problem stops the write: "name-invalid" or "name-taken"; "" for none.
	Problem string `json:"problem"`
	// Added: "marker" when the wizard wrote this cluster for this identity
	// before (into any file), "server" when a file holds its API address.
	Added string `json:"added"`
	// Replaces names the entries of this cluster the wizard wrote into the
	// target before, which the write replaces; "" when it adds.
	Replaces          string `json:"replaces"`
	StaticCredentials bool   `json:"staticCredentials"`
}

// Problems of a planned entry, and how a refused write tells them.
const (
	cloudProblemNameInvalid = "name-invalid"
	cloudProblemNameTaken   = "name-taken"
)

var cloudProblemText = map[string]string{
	cloudProblemNameInvalid: "the name is not valid",
	cloudProblemNameTaken:   "the name is used in the kubeconfig files already",
}

// previewWrite tells what writing req would do.
func (s *cloudService) previewWrite(req CloudWriteRequest) (CloudWritePreview, error) {
	clusters, target, err := s.writeInputs(req)
	if err != nil {
		return CloudWritePreview{}, err
	}
	template, err := parseCloudNameTemplate(req.NameTemplate)
	if err != nil {
		return CloudWritePreview{}, err
	}
	edit := readCloudKnown(withTarget(s.editor.paths(), target))
	exists := edit.exists[target]
	if exists && edit.hashes[target] == "" {
		return CloudWritePreview{}, errCloudTargetUnreadable
	}
	return CloudWritePreview{
		File: target, Exists: exists,
		Entries: planCloudNames(clusters, req.Names, template.name, s.readKnown(), target),
		Hashes:  edit.hashes, NeedsRestart: !watchedAtStart(target) || !exists,
	}, nil
}

// writeInputs are req's clusters, from its finished discovery, and the target file.
func (s *cloudService) writeInputs(req CloudWriteRequest) ([]CloudCluster, string, error) {
	target := cloudTargetPath(req.Target)
	if target == "" || len(req.Clusters) == 0 {
		return nil, "", errCloudRequest
	}
	discovered, err := s.discoveredClusters(req.JobID)
	if err != nil {
		return nil, "", err
	}
	byKey := map[string]CloudCluster{}
	for _, c := range discovered {
		byKey[c.Key] = c
	}
	seen := map[string]bool{}
	clusters := make([]CloudCluster, 0, len(req.Clusters))
	for _, key := range req.Clusters {
		c, ok := byKey[key]
		if !ok || seen[key] {
			return nil, "", errCloudRequest
		}
		if c.NotReady {
			return nil, "", &cloudError{Class: "not-ready", Message: fmt.Sprintf("%s is not ready and cannot be written yet", c.Name)}
		}
		seen[key] = true
		clusters = append(clusters, c)
	}
	return clusters, target, nil
}

// planCloudNames names each cluster's entries: the chosen names first,
// checked against the files' names and each other, then the defaults made
// unique against all of them — first those of clusters that replace their
// marked entries in target (their name, so a template changed since does not
// rename what is there), then the rest by their cloud's template (byTemplate).
// The names of a cluster's marked entries are its own: free for it unless
// another file defines them too, taken for every other cluster of the batch.
func planCloudNames(clusters []CloudCluster, chosen map[string]string, byTemplate func(CloudCluster) string, known cloudKnown, target string) []CloudPlannedEntry {
	inTarget := known.markedIn(target)
	plan := cloudNamePlan{used: map[string]bool{}, own: make([]map[string]bool, len(clusters))}
	for name := range known.names {
		plan.used[name] = true
	}
	planned := make([]CloudPlannedEntry, len(clusters))
	for i, c := range clusters {
		old := inTarget[c.Key]
		planned[i] = CloudPlannedEntry{
			Key: c.Key, StaticCredentials: c.StaticCredentials, Name: chosen[c.Key], Added: known.added(c), Replaces: old.first(),
		}
		plan.own[i] = map[string]bool{}
		for _, name := range old.all() {
			if !known.definedElsewhere(name, target) {
				plan.own[i][name] = true
			}
		}
	}
	for i := range planned {
		plan.checkChosen(i, &planned[i])
	}
	for _, replacing := range []bool{true, false} {
		for i, c := range clusters {
			if planned[i].Name == "" && (planned[i].Replaces != "") == replacing {
				plan.giveDefault(i, &planned[i], byTemplate(c))
			}
		}
	}
	return planned
}

// cloudNamePlan is the names a batch's planning holds: those in use, and
// each cluster's own (its marked entries' names).
type cloudNamePlan struct {
	used map[string]bool
	own  []map[string]bool
}

// taken is the test of a name for cluster i.
func (p cloudNamePlan) taken(i int) func(string) bool {
	return func(name string) bool { return p.used[name] && !p.own[i][name] }
}

// checkChosen marks the problem of cluster i's chosen name, or takes it.
func (p cloudNamePlan) checkChosen(i int, entry *CloudPlannedEntry) {
	switch {
	case entry.Name == "":
	case !validEntryName(entry.Name):
		entry.Problem = cloudProblemNameInvalid
	case p.taken(i)(entry.Name):
		entry.Problem = cloudProblemNameTaken
	default:
		p.used[entry.Name] = true
	}
}

// giveDefault names cluster i by the name it replaces, else byTemplate, made unique.
func (p cloudNamePlan) giveDefault(i int, entry *CloudPlannedEntry, byTemplate string) {
	base := entry.Replaces
	if base == "" {
		base = byTemplate
	}
	entry.Name = uniqueCloudName(base, p.taken(i))
	p.used[entry.Name] = true
}

// startWrite starts the job writing req; it returns the job's id.
func (s *cloudService) startWrite(req CloudWriteRequest) (string, error) {
	clusters, target, err := s.writeInputs(req)
	if err != nil {
		return "", err
	}
	if req.Hashes == nil {
		return "", errCloudNoPreview
	}
	p, err := s.provider(clusters[0].Provider)
	if err != nil {
		return "", err
	}
	template, err := parseCloudNameTemplate(req.NameTemplate)
	if err != nil {
		return "", err
	}
	planned := planCloudNames(clusters, req.Names, template.name, s.readKnown(), target)
	for _, entry := range planned {
		if entry.Problem != "" {
			return "", &cloudError{Class: entry.Problem, Message: fmt.Sprintf("%q cannot be written: %s", entry.Name, cloudProblemText[entry.Problem])}
		}
	}
	job, dir, err := s.installJob(cloudJobWrite, clusters[0].Provider, p.processLimit(), req.JobID)
	if err != nil {
		return "", err
	}
	job.addClusters(clusters)
	call := s.caller(clusters[0].Provider, filepath.Join(dir, "kubeconfig"))
	w := s.newCloudWrite(job, dir, target, req.Hashes, len(clusters), func(string) (cloudProvider, cloudCaller) { return p, call })
	w.apply = w.addEntries
	w.addUnits(clusters, planned, consentSet(req.Consent))
	return job.id, nil
}

// newCloudWrite is a write job's work, over n clusters; cloud gives each
// cluster's provider and caller. Its apply is the caller's to set.
func (s *cloudService) newCloudWrite(job *cloudJob, dir, target string, hashes map[string]string, n int,
	cloud func(provider string) (cloudProvider, cloudCaller)) *cloudWrite {
	w := &cloudWrite{
		service: s, cloud: cloud, job: job, dir: dir, target: target, hashes: hashes,
		env: newEnvList(s.runner.baseEnv(s.ctx)), entries: map[string]*cloudEntries{}, remaining: n, ready: make(chan struct{}),
	}
	if n == 0 {
		close(w.ready) // nothing to prepare: the edit runs at once
	}
	return w
}

func consentSet(keys []string) map[string]bool {
	set := map[string]bool{}
	for _, key := range keys {
		set[key] = true
	}
	return set
}

// cloudWrite is one write job's work: a wizard's write, or a sync's
// (cloud_sync_write.go), which has clusters of several clouds.
type cloudWrite struct {
	service *cloudService
	// cloud is a cluster's provider and the caller its CLI runs through.
	cloud  func(provider string) (cloudProvider, cloudCaller)
	job    *cloudJob
	dir    string
	target string
	hashes map[string]string
	// env is the environment of the wizard's runs, for the entries' pins.
	env *envList
	// apply makes the job's edit with the prepared entries; the result says
	// what was written, also when it failed.
	apply func(entries []*cloudEntries) (*CloudWriteResult, error)

	mu        sync.Mutex
	order     []string // keys, as requested
	entries   map[string]*cloudEntries
	remaining int           // credentials units not ended
	ready     chan struct{} // closed when remaining reaches 0
}

// addUnits adds a credentials unit per cluster and the write unit after them
// (the queue is first in, first out: the write is taken last).
func (w *cloudWrite) addUnits(clusters []CloudCluster, planned []CloudPlannedEntry, consent map[string]bool) {
	w.job.onUnitEnd = func(u *cloudUnit) {
		if u.Stage == cloudStageCredentials {
			w.credentialsEnded()
		}
	}
	units := make([]*cloudUnit, 0, len(clusters)+1)
	for i, cluster := range clusters {
		name, allowed := planned[i].Name, consent[cluster.Key]
		w.order = append(w.order, cluster.Key)
		path := filepath.Join(w.dir, fmt.Sprintf("entry-%d.kubeconfig", i))
		units = append(units, w.job.addUnitFor(cluster.Provider, cloudStageCredentials, cluster.Identity, cluster.Scope, cluster.Key,
			func(ctx context.Context) error { return w.credentials(ctx, cluster, name, allowed, path) }))
	}
	units = append(units, w.job.addUnit(cloudStageWrite, "", "", "", w.write))
	w.job.begin(units...)
}

// credentialsEnded counts a credentials unit out. Called under the job's
// lock; a unit ends once (a write job is never retried), and the count stops
// at zero all the same.
func (w *cloudWrite) credentialsEnded() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.remaining == 0 {
		return
	}
	w.remaining--
	if w.remaining == 0 {
		close(w.ready)
	}
}

// credentials has the CLI write cluster's entry into path and prepares it.
// An entry whose plugin is named by a path with a version in it is kept, with
// a notice: it stops working once that version is removed.
func (w *cloudWrite) credentials(ctx context.Context, cluster CloudCluster, name string, consent bool, path string) error {
	if cluster.StaticCredentials && !consent {
		return cloudFailure("its entry would hold a secret; it is written only with your consent")
	}
	provider, call := w.cloud(cluster.Provider)
	defer func() { _ = os.Remove(path) }()
	if err := provider.credentials(ctx, call, cluster, path); err != nil {
		return err
	}
	data, err := readFileWithin(path, cloudEntryMaxSize)
	if err != nil {
		return cloudFailure("the CLI wrote no kubeconfig for it")
	}
	plugins := map[string]bool{}
	for _, plugin := range provider.plugins() {
		plugins[plugin] = true
	}
	rules := cloudEntryRules{
		plugins: plugins, allowStatic: consent && cluster.StaticCredentials,
		forbiddenDirs: cloudForbiddenDirs(w.dir), lookPath: w.service.lookPath,
	}
	entries, err := prepareCloudEntries(data, cluster, name, provider.pin(cluster, w.env), rules)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.entries == nil {
		return cloudFailure("the write ended before this cluster's entry was ready")
	}
	w.entries[cluster.Key] = entries
	if command := entries.command(); versionedPath(command) {
		return &cloudNotice{Class: cloudNoticeVersionedPath, Message: fmt.Sprintf(
			"the entry runs %s by a path with a version in it: it stops working when the CLI is upgraded and that version is removed; "+
				"put the command in PATH and write the cluster again", command)}
	}
	return nil
}

// write waits for every credentials unit, then makes the job's edit (apply).
func (w *cloudWrite) write(ctx context.Context) error {
	select {
	case <-w.ready:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		return err // a cancel wins over a ready that came at the same time
	}
	result, err := w.apply(w.takeEntries())
	w.job.setResult(result)
	return err
}

// addEntries is a wizard's write: the prepared entries go into the target in
// one edit, and the target into the selection.
func (w *cloudWrite) addEntries(entries []*cloudEntries) (*CloudWriteResult, error) {
	result := &CloudWriteResult{File: w.target}
	if len(entries) == 0 {
		result.Error = "no cluster's entry could be prepared"
		return result, cloudFailure("%s", result.Error)
	}
	edit, created, err := w.service.editor.addCloudEntries(w.target, w.hashes, entries)
	if err != nil {
		result.Error = err.Error()
		return result, err
	}
	result.EditID, result.NeedsRestart = edit.EditID, created || !watchedAtStart(w.target)
	result.Written = writtenEntries(entries)
	if err := selectKubeconfigTarget(w.target); err != nil {
		result.NotSelected = true
	}
	return result, nil
}

// writtenEntries are entries as a result names them.
func writtenEntries(entries []*cloudEntries) []CloudWrittenEntry {
	written := make([]CloudWrittenEntry, 0, len(entries))
	for _, e := range entries {
		written = append(written, CloudWrittenEntry{Key: e.key, Name: e.name})
	}
	return written
}

// takeEntries are the prepared entries in the requested order; the write
// keeps them no longer (one may hold a secret).
func (w *cloudWrite) takeEntries() []*cloudEntries {
	w.mu.Lock()
	defer w.mu.Unlock()
	var entries []*cloudEntries
	for _, key := range w.order {
		if e := w.entries[key]; e != nil {
			entries = append(entries, e)
		}
	}
	w.entries = nil
	return entries
}

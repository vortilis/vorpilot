// kubeconfig_view.go — the model of the Desktop kubeconfig page: the files of
// the active selection, their contexts, clusters and users as the app sees
// them, and what is wrong with them.
//
// The files are the list client-go loads (the loading rules' Precedence: every
// file KUBECONFIG names, as Desktop applied the selection, or ~/.kube/config).
// Each is read on its own and merged the way client-go merges them: a name is
// taken whole from the first file that defines it, current-context from the
// first file that sets one. Definitions a later file repeats stay in the model,
// marked shadowedBy, so the page can show what is overridden.
//
// The model carries no credential: certificates are summarised, tokens
// decoded only for their claims, exec arguments masked, env and auth-provider
// values dropped (kubeconfig_view_credentials.go, kubeconfig_view_exec.go), and
// a file that does not load is told by the class of its error
// (DescribeKubeconfigLoadError).
//
// Read-only: GetKubeconfigView reads the files anew on every call and keeps
// nothing between calls.
package backend

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"vortilis.com/vorpilot/internal/kubernetes"
)

// kubeconfigViewMaxFileSize bounds what the page reads of one file. client-go
// has no such bound: a larger file is left out of the page (which then says it
// may differ from what the app uses), not out of the app.
const kubeconfigViewMaxFileSize = 16 << 20

// Problem severities.
const (
	problemError   = "error"
	problemWarning = "warning"
	problemInfo    = "info"
)

// Entity kinds, as IDs and messages name them.
const (
	kindContext = "context"
	kindCluster = "cluster"
	kindUser    = "user"
)

// KubeconfigView is the kubeconfig page's model.
type KubeconfigView struct {
	Files []KubeconfigViewFile `json:"files"`
	// CurrentContext is kubectl's current context of the merge ("" when no file sets one).
	CurrentContext string                  `json:"currentContext"`
	Contexts       []KubeconfigViewContext `json:"contexts"`
	Clusters       []KubeconfigViewCluster `json:"clusters"`
	Users          []KubeconfigViewUser    `json:"users"`
	// Problems are sorted errors first, then warnings, then notes.
	Problems []KubeconfigViewProblem `json:"problems"`
	// LoadFails: a file of the list does not load, so client-go (kubectl and
	// VorPilot alike) loads none of them while it stays so.
	LoadFails bool `json:"loadFails"`
	// Partial: a file was left out of the page; what it shows may differ from
	// what the app uses.
	Partial bool `json:"partial"`
}

// KubeconfigViewFile is one file of the list, in merge order.
type KubeconfigViewFile struct {
	Path string `json:"path"`
	// Label is the file name, with its directory when two files share a name.
	Label string `json:"label"`
	// Order is the 1-based place in the merge: a lower one wins a shared name.
	Order    int    `json:"order"`
	Exists   bool   `json:"exists"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"` // RFC3339, "" when the file is missing
	// Error says why the file was not read ("" when it was), never quoting it.
	Error    string `json:"error"`
	Contexts int    `json:"contexts"`
	// Hash is the hex sha256 of the bytes this model was built from: an edit
	// carries it and is refused when the file changed since.
	Hash string `json:"hash"`
	// Writable: the file (a link's target) and its directory can be written.
	Writable bool `json:"writable"`
	// Unsupported says why the page shows the file but does not edit it ("" when it does).
	Unsupported string `json:"unsupported"`
	// DuplicateOf is the earlier entry of the list that is this same file
	// (through a symbolic link); neither is edited.
	DuplicateOf string `json:"duplicateOf"`
}

// KubeconfigViewContext is one file's definition of a context.
type KubeconfigViewContext struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	File string `json:"file"`
	// ShadowedBy is the file whose definition of the name is in effect; "" for
	// the definition in effect itself.
	ShadowedBy string `json:"shadowedBy"`
	Cluster    string `json:"cluster"` // as the file names it
	User       string `json:"user"`
	Namespace  string `json:"namespace"`
	// ClusterID and UserID are the definitions in effect the names resolve to:
	// "" for an empty name or a name no file defines. Empty for a shadowed context.
	ClusterID string `json:"clusterId"`
	UserID    string `json:"userId"`
	Current   bool   `json:"current"`
}

// KubeconfigViewProblem is one thing wrong with the files.
type KubeconfigViewProblem struct {
	Severity string `json:"severity"` // "error", "warning" or "info"
	Code     string `json:"code"`     // stable kind of problem, for the page's grouping and tests
	Message  string `json:"message"`
	EntityID string `json:"entityId"` // "" for a problem of a file or of the whole list
	File     string `json:"file"`
}

// kubeconfigSource is one file of the list as read.
type kubeconfigSource struct {
	view   KubeconfigViewFile
	config *clientcmdapi.Config // nil when the file was not read
	failed bool                 // the file exists and client-go cannot load it
	// data are the bytes read (nil when not read): an edit works from these
	// very bytes — hash, model, rewrite and backup — so it reads a file once.
	data []byte
	// statOK: os.Stat succeeded — client-go's test of an existing file
	// (GetDefaultFilename), where Exists also counts a file stat refuses.
	statOK bool
}

// kubeconfigViewBuilder assembles one KubeconfigView; it lives for one call.
type kubeconfigViewBuilder struct {
	now     time.Time
	sources []*kubeconfigSource
	view    KubeconfigView
	// The order of the file whose definition of a name is in effect.
	contexts, clusters, users map[string]int
	usedClusters, usedUsers   map[string]bool
	certificates              map[string]certificateSummary
}

// GetKubeconfigView returns the kubeconfig page's model for the files the app
// loads. Read-only; safe to call at any time. Nothing is logged: the page
// reloads it on every focus.
func (b *ScoutBackend) GetKubeconfigView() KubeconfigView {
	return buildKubeconfigView(clientcmd.NewDefaultClientConfigLoadingRules().Precedence, time.Now())
}

// buildKubeconfigView builds the model of paths, in merge order; now dates
// certificates and tokens.
func buildKubeconfigView(paths []string, now time.Time) KubeconfigView {
	view, _ := buildKubeconfigViewWithSources(paths, now)
	return view
}

// buildKubeconfigViewWithSources builds the model and returns the files as
// read too, bytes included: an edit works from those very bytes.
func buildKubeconfigViewWithSources(paths []string, now time.Time) (KubeconfigView, []*kubeconfigSource) {
	b := &kubeconfigViewBuilder{
		now:          now,
		usedClusters: map[string]bool{},
		usedUsers:    map[string]bool{},
		certificates: map[string]certificateSummary{},
		view: KubeconfigView{
			Files:    []KubeconfigViewFile{},
			Contexts: []KubeconfigViewContext{},
			Clusters: []KubeconfigViewCluster{},
			Users:    []KubeconfigViewUser{},
			Problems: []KubeconfigViewProblem{},
		},
	}
	b.readSources(paths)
	b.contexts = b.definitionOrders(func(c *clientcmdapi.Config) []string { return sortedKeys(c.Contexts) })
	b.clusters = b.definitionOrders(func(c *clientcmdapi.Config) []string { return sortedKeys(c.Clusters) })
	b.users = b.definitionOrders(func(c *clientcmdapi.Config) []string { return sortedKeys(c.AuthInfos) })
	b.view.CurrentContext = b.currentContext()
	b.addContexts()
	b.addClusters()
	b.addUsers()
	sortProblems(b.view.Problems)
	return b.view, b.sources
}

// readSources reads every file of paths, skipping empty entries (as client-go's
// Load does) and repeats (as its default loading rules drop them), and labels
// them.
func (b *kubeconfigViewBuilder) readSources(paths []string) {
	seen := map[string]bool{}
	for _, path := range paths {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		source := readKubeconfigSource(path, len(b.sources)+1)
		b.sources = append(b.sources, source)
	}
	labelSources(b.sources)
	markDuplicates(b.sources)
	for _, source := range b.sources {
		b.view.Files = append(b.view.Files, source.view)
		b.fileProblems(source)
		b.editProblems(source)
	}
}

// readKubeconfigSource reads and parses one file the way clientcmd.LoadFromFile
// does (origin stamped, local paths resolved against the file's directory),
// once, within kubeconfigViewMaxFileSize.
func readKubeconfigSource(path string, order int) *kubeconfigSource {
	source := &kubeconfigSource{view: KubeconfigViewFile{Path: path, Label: filepath.Base(path), Order: order}}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return source // client-go skips a missing file
	}
	source.view.Exists = true
	if err != nil {
		source.view.Error, source.failed = kubernetes.DescribeKubeconfigLoadError(err), true
		return source
	}
	source.statOK = true
	source.view.Size = info.Size()
	source.view.Modified = info.ModTime().UTC().Format(time.RFC3339)
	if info.IsDir() {
		source.view.Error, source.failed = "is a directory, not a file", true
		return source
	}
	data, err := readFileWithin(path, kubeconfigViewMaxFileSize)
	if errors.Is(err, errFileTooLarge) {
		// Left out of the page, not out of the app: not a failed load.
		source.view.Error = "larger than 16 MiB, not shown here"
		return source
	}
	if err != nil {
		source.view.Error, source.failed = kubernetes.DescribeKubeconfigLoadError(err), true
		return source
	}
	source.data = data
	source.view.Hash = fileHash(data)
	source.view.Writable = fileWritable(path)
	config, err := clientcmd.Load(data)
	if err != nil {
		source.view.Error, source.failed = kubernetes.DescribeKubeconfigLoadError(err), true
		return source
	}
	stampOrigin(config, path)
	if err := clientcmd.ResolveLocalPaths(config); err != nil {
		source.view.Error, source.failed = "its relative paths cannot be resolved", true
		return source
	}
	source.config = config
	source.view.Contexts = len(config.Contexts)
	source.view.Unsupported = unsupportedReason(data)
	return source
}

// errFileTooLarge is readFileWithin's answer for a file over its limit.
var errFileTooLarge = errors.New("file too large")

// readFileWithin reads path whole if it holds at most limit bytes.
func readFileWithin(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errFileTooLarge
	}
	return data, nil
}

// stampOrigin sets LocationOfOrigin on every entry, as clientcmd.LoadFromFile
// does: ResolveLocalPaths resolves against it.
func stampOrigin(config *clientcmdapi.Config, path string) {
	for _, entry := range config.AuthInfos {
		entry.LocationOfOrigin = path
	}
	for _, entry := range config.Clusters {
		entry.LocationOfOrigin = path
	}
	for _, entry := range config.Contexts {
		entry.LocationOfOrigin = path
	}
}

// labelSources names each file by its base name, adding the parent directory
// where two files share one.
func labelSources(sources []*kubeconfigSource) {
	count := map[string]int{}
	for _, source := range sources {
		count[filepath.Base(source.view.Path)]++
	}
	for _, source := range sources {
		base := filepath.Base(source.view.Path)
		if count[base] > 1 {
			source.view.Label = filepath.Join(filepath.Base(filepath.Dir(source.view.Path)), base)
		}
	}
}

// fileProblems records what keeps a file out of the merge.
func (b *kubeconfigViewBuilder) fileProblems(source *kubeconfigSource) {
	view := source.view
	switch {
	case !view.Exists:
		b.addProblem(problemWarning, "file-missing", "", view.Path,
			fmt.Sprintf("%s is not found: kubectl and VorPilot skip it.", view.Label))
	case source.failed:
		b.view.LoadFails, b.view.Partial = true, true
		b.addProblem(problemError, "file-invalid", "", view.Path, fmt.Sprintf(
			"%s: %s. While it stays so, kubectl and VorPilot load none of these files; VorPilot keeps the clusters it loaded before.",
			view.Label, view.Error))
	case view.Error != "":
		b.view.Partial = true
		b.addProblem(problemWarning, "file-skipped", "", view.Path, fmt.Sprintf("%s is %s.", view.Label, view.Error))
	}
}

// editProblems records why a loaded file is not offered for editing.
func (b *kubeconfigViewBuilder) editProblems(source *kubeconfigSource) {
	view := source.view
	if source.config == nil {
		return
	}
	switch {
	case view.DuplicateOf != "":
		b.addProblem(problemWarning, "file-duplicated", "", view.Path, fmt.Sprintf(
			"%s is the same file as %s: its definitions are listed twice, and the page does not edit either.",
			view.Label, b.labelOf(view.DuplicateOf)))
	case view.Unsupported != "":
		b.addProblem(problemInfo, "file-unsupported", "", view.Path,
			fmt.Sprintf("%s %s: the page shows it but does not edit it.", view.Label, view.Unsupported))
	case !view.Writable:
		b.addProblem(problemInfo, "file-read-only", "", view.Path,
			fmt.Sprintf("%s cannot be written: the page shows it but does not edit it.", view.Label))
	}
}

// labelOf is the label of the listed file at path.
func (b *kubeconfigViewBuilder) labelOf(path string) string {
	for _, source := range b.sources {
		if source.view.Path == path {
			return source.view.Label
		}
	}
	return filepath.Base(path)
}

// definitionOrders maps every name names lists to the order of the first
// file defining it: the definition client-go keeps.
func (b *kubeconfigViewBuilder) definitionOrders(names func(*clientcmdapi.Config) []string) map[string]int {
	orders := map[string]int{}
	for _, source := range b.sources {
		if source.config == nil {
			continue
		}
		for _, name := range names(source.config) {
			if _, taken := orders[name]; !taken {
				orders[name] = source.view.Order
			}
		}
	}
	return orders
}

// currentContext is the first current-context a file of the list sets.
func (b *kubeconfigViewBuilder) currentContext() string {
	for _, source := range b.sources {
		if source.config != nil && source.config.CurrentContext != "" {
			return source.config.CurrentContext
		}
	}
	return ""
}

// source returns the file of the given order.
func (b *kubeconfigViewBuilder) source(order int) *kubeconfigSource {
	return b.sources[order-1]
}

// entityID identifies one file's definition of a name: unique, since a file
// that defines a name twice does not load.
func entityID(kind string, order int, name string) string {
	return fmt.Sprintf("%s:%d:%s", kind, order, name)
}

// referenceID resolves a context's reference to the definition in effect;
// "" for an empty name or one no file defines.
func referenceID(kind string, orders map[string]int, name string) string {
	order, ok := orders[name]
	if name == "" || !ok {
		return ""
	}
	return entityID(kind, order, name)
}

// shadowedBy returns the file in effect for a name a later file repeats, and
// records the override; "" when source's definition is the one in effect.
func (b *kubeconfigViewBuilder) shadowedBy(kind, name string, source *kubeconfigSource, orders map[string]int, id string) string {
	winner := orders[name]
	if winner == source.view.Order {
		return ""
	}
	winning := b.source(winner).view
	b.addProblem(problemWarning, "shadowed", id, source.view.Path, fmt.Sprintf(
		"%s %q in %s is overridden by the one in %s.", kindTitle(kind), name, source.view.Label, winning.Label))
	return winning.Path
}

// addContexts adds every definition of a context, and marks the clusters and
// users the contexts in effect use.
func (b *kubeconfigViewBuilder) addContexts() {
	for _, source := range b.sources {
		if source.config == nil {
			continue
		}
		for _, name := range sortedKeys(source.config.Contexts) {
			b.view.Contexts = append(b.view.Contexts, b.contextEntity(source, name))
		}
	}
	if current := b.view.CurrentContext; current != "" {
		if _, ok := b.contexts[current]; !ok {
			b.addProblem(problemWarning, "current-context-missing", "", "",
				fmt.Sprintf("The current context %q is not defined in any file.", current))
		}
	}
}

// contextEntity builds source's definition of context name.
func (b *kubeconfigViewBuilder) contextEntity(source *kubeconfigSource, name string) KubeconfigViewContext {
	context := source.config.Contexts[name]
	entity := KubeconfigViewContext{
		ID:        entityID(kindContext, source.view.Order, name),
		Name:      name,
		File:      source.view.Path,
		Cluster:   context.Cluster,
		User:      context.AuthInfo,
		Namespace: context.Namespace,
	}
	entity.ShadowedBy = b.shadowedBy(kindContext, name, source, b.contexts, entity.ID)
	if entity.ShadowedBy != "" {
		return entity
	}
	entity.Current = name == b.view.CurrentContext
	entity.ClusterID = referenceID(kindCluster, b.clusters, context.Cluster)
	entity.UserID = referenceID(kindUser, b.users, context.AuthInfo)
	if entity.ClusterID != "" {
		b.usedClusters[context.Cluster] = true
	}
	if entity.UserID != "" {
		b.usedUsers[context.AuthInfo] = true
	}
	b.contextProblems(entity, source)
	return entity
}

// contextProblems records what is wrong with a context in effect: a cluster
// Scout cannot find leaves the context out of the app, a missing user only
// drops its credentials.
func (b *kubeconfigViewBuilder) contextProblems(entity KubeconfigViewContext, source *kubeconfigSource) {
	switch {
	case entity.Cluster == "":
		b.addProblem(problemError, "context-no-cluster", entity.ID, entity.File,
			fmt.Sprintf("Context %q names no cluster: VorPilot does not show it.", entity.Name))
	case entity.ClusterID == "":
		b.addProblem(problemError, "context-missing-cluster", entity.ID, entity.File, fmt.Sprintf(
			"Context %q uses cluster %q, which no file defines: VorPilot does not show it.", entity.Name, entity.Cluster))
	default:
		_, own := source.config.Clusters[entity.Cluster]
		b.foreignDefinition(entity, kindCluster, entity.Cluster, own, b.clusters, source)
	}
	switch {
	case entity.User == "":
	case entity.UserID == "":
		b.addProblem(problemWarning, "context-missing-user", entity.ID, entity.File, fmt.Sprintf(
			"Context %q uses user %q, which no file defines: its requests go without credentials.", entity.Name, entity.User))
	default:
		_, own := source.config.AuthInfos[entity.User]
		b.foreignDefinition(entity, kindUser, entity.User, own, b.users, source)
	}
}

// foreignDefinition records a context that gets another file's cluster or
// user although its own file defines that name: an earlier file overrides it.
func (b *kubeconfigViewBuilder) foreignDefinition(entity KubeconfigViewContext, kind, name string, own bool, orders map[string]int, source *kubeconfigSource) {
	winner := orders[name]
	if !own || winner == source.view.Order {
		return
	}
	b.addProblem(problemWarning, "context-foreign-definition", entity.ID, entity.File, fmt.Sprintf(
		"Context %q gets %s %q from %s: the one in its own file %s is overridden.",
		entity.Name, kind, name, b.source(winner).view.Label, source.view.Label))
}

// addClusters adds every definition of a cluster with its summary; the
// problems of its TLS and certificate are recorded for a cluster in use only.
func (b *kubeconfigViewBuilder) addClusters() {
	for _, source := range b.sources {
		if source.config == nil {
			continue
		}
		for _, name := range sortedKeys(source.config.Clusters) {
			entity := KubeconfigViewCluster{ID: entityID(kindCluster, source.view.Order, name), Name: name, File: source.view.Path}
			entity.ShadowedBy = b.shadowedBy(kindCluster, name, source, b.clusters, entity.ID)
			issues := b.describeCluster(&entity, source.config.Clusters[name])
			if entity.ShadowedBy == "" {
				entity.Used = b.usedClusters[name]
				b.entityProblems(kindCluster, name, entity.ID, entity.File, entity.Used, issues)
			}
			b.view.Clusters = append(b.view.Clusters, entity)
		}
	}
}

// addUsers adds every definition of a user with its summary; the problems of
// its credentials are recorded for a user in use only.
func (b *kubeconfigViewBuilder) addUsers() {
	for _, source := range b.sources {
		if source.config == nil {
			continue
		}
		for _, name := range sortedKeys(source.config.AuthInfos) {
			entity := KubeconfigViewUser{ID: entityID(kindUser, source.view.Order, name), Name: name, File: source.view.Path}
			entity.ShadowedBy = b.shadowedBy(kindUser, name, source, b.users, entity.ID)
			issues := b.describeUser(&entity, source.config.AuthInfos[name])
			if entity.ShadowedBy == "" {
				entity.Used = b.usedUsers[name]
				b.entityProblems(kindUser, name, entity.ID, entity.File, entity.Used, issues)
			}
			b.view.Users = append(b.view.Users, entity)
		}
	}
}

// entityProblems records a cluster's or user's problems: its credential
// issues when a context uses it, a note that nothing does otherwise.
func (b *kubeconfigViewBuilder) entityProblems(kind, name, id, file string, used bool, issues []credentialIssue) {
	if !used {
		b.addProblem(problemInfo, "unused", id, file, fmt.Sprintf("%s %q is not used by any context.", kindTitle(kind), name))
		return
	}
	for _, issue := range issues {
		b.addProblem(issue.severity, issue.code, id, file, fmt.Sprintf("%s %q: %s", kindTitle(kind), name, issue.text))
	}
}

func (b *kubeconfigViewBuilder) addProblem(severity, code, entityID, file, message string) {
	b.view.Problems = append(b.view.Problems, KubeconfigViewProblem{
		Severity: severity, Code: code, Message: message, EntityID: entityID, File: file,
	})
}

// severityRank orders problems: errors first.
var severityRank = map[string]int{problemError: 0, problemWarning: 1, problemInfo: 2}

func sortProblems(problems []KubeconfigViewProblem) {
	sort.SliceStable(problems, func(i, j int) bool {
		if severityRank[problems[i].Severity] != severityRank[problems[j].Severity] {
			return severityRank[problems[i].Severity] < severityRank[problems[j].Severity]
		}
		return problems[i].Message < problems[j].Message
	})
}

// kindTitle is a kind at the start of a sentence.
func kindTitle(kind string) string {
	switch kind {
	case kindContext:
		return "Context"
	case kindCluster:
		return "Cluster"
	default:
		return "User"
	}
}

// sortedKeys returns m's keys in order, so the model is the same on every call.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

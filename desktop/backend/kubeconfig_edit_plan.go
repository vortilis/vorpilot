// kubeconfig_edit_plan.go — what each kubeconfig edit changes, decided on a
// model built anew from the files, never on what the page sent.
//
// Every operation becomes changes to one or more files (a rename of the
// current context writes two, a delete every file it reaches), each as two
// parallel lists: the YAML edits (kubeconfig_edit_yaml.go) and the same edits
// on client-go's Config, which the YAML result must equal before it is written.
//
// The rules the page also shows:
//   - an entry is addressed by kind, name and file, and must be the one the
//     model holds there; rename, namespace, re-point and use act on the
//     definition in effect only;
//   - a context is re-pointed, and a new one is made, only with a cluster and
//     user whose definitions in effect are in the context's own file — a file
//     stays usable on its own;
//   - current-context is written where kubectl writes it: the first existing
//     file of the list (client-go's GetDefaultFilename), which then wins the
//     merge; a rename of the current context moves it there too;
//   - deleting a selection takes what hangs on it and keeps what others
//     still use (kubeconfig_edit_delete.go).
package backend

import (
	"strings"
	"unicode"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Edit operations (and opDeleteEntries, kubeconfig_edit_delete.go).
const (
	opRenameContext = "rename-context"
	opSetNamespace  = "set-namespace"
	opSetCluster    = "set-cluster"
	opSetUser       = "set-user"
	opUseContext    = "use-context"
	opCreateContext = "create-context"
)

// maxEntryNameLength bounds a new name: longer is not a name anyone types.
const maxEntryNameLength = 253

// KubeconfigEditRequest is one edit the page asks for.
type KubeconfigEditRequest struct {
	Op string `json:"op"`
	// File and Name address the entry (for create-context: the cluster's file).
	File string `json:"file"`
	Name string `json:"name"`
	// NewName: rename-context and create-context.
	NewName string `json:"newName"`
	// Value: the namespace, cluster or user of set-namespace, set-cluster, set-user.
	Value string `json:"value"`
	// Cluster, User, Namespace: create-context.
	Cluster   string `json:"cluster"`
	User      string `json:"user"`
	Namespace string `json:"namespace"`
	// Entries: the selection delete-entries deletes (kubeconfig_edit_delete.go).
	Entries []KubeconfigEntryRef `json:"entries"`
	// DeleteUnused: delete-entries also deletes each deleted context's cluster
	// and user of the same file when no context in effect uses them afterwards.
	DeleteUnused bool `json:"deleteUnused"`
	// Hashes are the files' hashes as the page saw them, by path.
	Hashes map[string]string `json:"hashes"`
}

// kubeconfigEditSet is the files as read for one edit.
type kubeconfigEditSet struct {
	view    KubeconfigView
	sources []*kubeconfigSource
}

// fileChange is what an edit does to one file.
type fileChange struct {
	source *kubeconfigSource
	yaml   []func(*kubeconfigDocument) error
	config []func(*clientcmdapi.Config)
}

// editPlan is an edit's changes, in the order the files are written.
type editPlan struct {
	changes []*fileChange
}

// change returns the change of source's file, adding it on first use.
func (p *editPlan) change(source *kubeconfigSource) *fileChange {
	for _, c := range p.changes {
		if c.source == source {
			return c
		}
	}
	c := &fileChange{source: source}
	p.changes = append(p.changes, c)
	return c
}

// planEdit decides what req changes.
func planEdit(set *kubeconfigEditSet, req KubeconfigEditRequest) (*editPlan, error) {
	switch req.Op {
	case opRenameContext:
		return planRename(set, req)
	case opDeleteEntries:
		return planDeleteEntries(set, req)
	case opSetNamespace, opSetCluster, opSetUser:
		return planSetField(set, req)
	case opUseContext:
		return planUseContext(set, req)
	case opCreateContext:
		return planCreate(set, req)
	}
	return nil, editError(editNotFound, "unknown edit %q.", req.Op)
}

func planRename(set *kubeconfigEditSet, req KubeconfigEditRequest) (*editPlan, error) {
	context, source, err := set.contextInEffect(req.Name, req.File)
	if err != nil {
		return nil, err
	}
	if err := set.checkNewContextName(req.NewName); err != nil {
		return nil, err
	}
	plan := &editPlan{}
	from, to := context.Name, req.NewName
	change := plan.change(source)
	change.yaml = append(change.yaml, func(d *kubeconfigDocument) error { return d.renameContext(from, to) })
	change.config = append(change.config, func(c *clientcmdapi.Config) {
		c.Contexts[to] = c.Contexts[from]
		delete(c.Contexts, from)
	})
	if set.view.CurrentContext == from {
		if err := set.planCurrentContext(plan, to); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func planSetField(set *kubeconfigEditSet, req KubeconfigEditRequest) (*editPlan, error) {
	context, source, err := set.contextInEffect(req.Name, req.File)
	if err != nil {
		return nil, err
	}
	key, value := map[string]string{opSetNamespace: "namespace", opSetCluster: "cluster", opSetUser: "user"}[req.Op], req.Value
	switch {
	case req.Op == opSetCluster:
		err = set.checkSameFile(kindCluster, value, source)
	case req.Op == opSetUser && value != "":
		err = set.checkSameFile(kindUser, value, source)
	case req.Op == opSetNamespace && value != "" && !validEntryName(value):
		err = editError(editNameInvalid, "%q is not a namespace name.", value)
	}
	if err != nil {
		return nil, err
	}
	plan := &editPlan{}
	change := plan.change(source)
	name := context.Name
	change.yaml = append(change.yaml, func(d *kubeconfigDocument) error { return d.setContextField(name, key, value) })
	change.config = append(change.config, func(c *clientcmdapi.Config) { setConfigContextField(c.Contexts[name], key, value) })
	return plan, nil
}

func planUseContext(set *kubeconfigEditSet, req KubeconfigEditRequest) (*editPlan, error) {
	context, _, err := set.contextInEffect(req.Name, req.File)
	if err != nil {
		return nil, err
	}
	plan := &editPlan{}
	return plan, set.planCurrentContext(plan, context.Name)
}

func planCreate(set *kubeconfigEditSet, req KubeconfigEditRequest) (*editPlan, error) {
	if err := set.checkNewContextName(req.NewName); err != nil {
		return nil, err
	}
	cluster := set.clusterInEffect(req.Cluster)
	if cluster == nil {
		return nil, editError(editNotFound, "cluster %q is not defined.", req.Cluster)
	}
	source := set.source(cluster.File)
	if req.File != cluster.File || source == nil {
		return nil, editError(editFileChanged, "cluster %q is not in that file any more.", req.Cluster)
	}
	if req.User != "" {
		if err := set.checkSameFile(kindUser, req.User, source); err != nil {
			return nil, err
		}
	}
	if req.Namespace != "" && !validEntryName(req.Namespace) {
		return nil, editError(editNameInvalid, "%q is not a namespace name.", req.Namespace)
	}
	plan := &editPlan{}
	change := plan.change(source)
	name, clusterName, user, namespace := req.NewName, req.Cluster, req.User, req.Namespace
	change.yaml = append(change.yaml, func(d *kubeconfigDocument) error {
		d.appendContext(name, clusterName, user, namespace)
		return nil
	})
	change.config = append(change.config, func(c *clientcmdapi.Config) {
		c.Contexts[name] = &clientcmdapi.Context{Cluster: clusterName, AuthInfo: user, Namespace: namespace}
	})
	return plan, nil
}

// planCurrentContext writes current-context where kubectl does.
func (set *kubeconfigEditSet) planCurrentContext(plan *editPlan, name string) error {
	first := set.firstExisting()
	if first == nil {
		return editError(editFileChanged, "no file of the list exists.")
	}
	change := plan.change(first)
	change.yaml = append(change.yaml, func(d *kubeconfigDocument) error {
		d.setCurrentContext(name)
		return nil
	})
	change.config = append(change.config, func(c *clientcmdapi.Config) { c.CurrentContext = name })
	return nil
}

// deleteFrom deletes kind's entry name in change's file.
func deleteFrom(change *fileChange, kind, name string) {
	change.yaml = append(change.yaml, func(d *kubeconfigDocument) error { return d.deleteEntry(kind, name) })
	change.config = append(change.config, func(c *clientcmdapi.Config) {
		switch kind {
		case kindContext:
			delete(c.Contexts, name)
		case kindCluster:
			delete(c.Clusters, name)
		default:
			delete(c.AuthInfos, name)
		}
	})
}

func setConfigContextField(context *clientcmdapi.Context, key, value string) {
	switch key {
	case "namespace":
		context.Namespace = value
	case "cluster":
		context.Cluster = value
	default:
		context.AuthInfo = value
	}
}

// validEntryName: not empty, no surrounding blanks, no control characters
// (a new line would break the file), within maxEntryNameLength.
func validEntryName(name string) bool {
	if name == "" || name != strings.TrimSpace(name) || len(name) > maxEntryNameLength {
		return false
	}
	return strings.IndexFunc(name, unicode.IsControl) < 0
}

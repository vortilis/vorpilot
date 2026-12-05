// kubeconfig_edit_set.go — the lookups an edit's plan makes in the files as
// read: an entry by kind, name and file; the definition in effect of a name;
// whether a name is free; whether a cluster or user is defined, in effect, in
// a given file; the first existing file; and whether a file may be edited at
// all.
package backend

import "time"

// readKubeconfigEditSet reads paths for one edit: the model and the sources
// with their bytes.
func readKubeconfigEditSet(paths []string, now time.Time) *kubeconfigEditSet {
	view, sources := buildKubeconfigViewWithSources(paths, now)
	return &kubeconfigEditSet{view: view, sources: sources}
}

// checkHashes refuses when any file of the list — not only the ones an edit
// writes: what a delete takes and keeps depends on all of them — differs from
// what the page saw, or the list itself changed.
func (set *kubeconfigEditSet) checkHashes(hashes map[string]string) error {
	listed := map[string]bool{}
	for _, source := range set.sources {
		listed[source.view.Path] = true
		if hash, seen := hashes[source.view.Path]; !seen || hash != source.view.Hash {
			return editError(editFileChanged, "%s changed since the page read it.", source.view.Label)
		}
	}
	for path := range hashes {
		if !listed[path] {
			return editError(editFileChanged, "the list of kubeconfig files changed since the page read it.")
		}
	}
	return nil
}

// source is the listed file at path, nil when it is not listed.
func (set *kubeconfigEditSet) source(path string) *kubeconfigSource {
	for _, source := range set.sources {
		if source.view.Path == path {
			return source
		}
	}
	return nil
}

// firstExisting is the file kubectl writes current-context to.
func (set *kubeconfigEditSet) firstExisting() *kubeconfigSource {
	for _, source := range set.sources {
		if source.statOK {
			return source
		}
	}
	return nil
}

// context is the definition of context name in file.
func (set *kubeconfigEditSet) context(name, file string) (*KubeconfigViewContext, *kubeconfigSource, error) {
	for i := range set.view.Contexts {
		context := &set.view.Contexts[i]
		if context.Name == name && context.File == file {
			return context, set.source(file), nil
		}
	}
	return nil, nil, editError(editFileChanged, "context %q is no longer in that file.", name)
}

// contextInEffect is context's definition in file, which must be the one in effect.
func (set *kubeconfigEditSet) contextInEffect(name, file string) (*KubeconfigViewContext, *kubeconfigSource, error) {
	context, source, err := set.context(name, file)
	if err != nil {
		return nil, nil, err
	}
	if context.ShadowedBy != "" {
		return nil, nil, editError(editOtherFile, "context %q of this file is overridden by another file's.", name)
	}
	return context, source, nil
}

// checkNewContextName refuses a name that is not one or that a file already defines.
func (set *kubeconfigEditSet) checkNewContextName(name string) error {
	if !validEntryName(name) {
		return editError(editNameInvalid, "%q is not a context name.", name)
	}
	for _, context := range set.view.Contexts {
		if context.Name == name {
			return editError(editNameTaken, "context %q is already defined.", name)
		}
	}
	return nil
}

// clusterInEffect is the definition in effect of cluster name.
func (set *kubeconfigEditSet) clusterInEffect(name string) *KubeconfigViewCluster {
	for i := range set.view.Clusters {
		if set.view.Clusters[i].Name == name && set.view.Clusters[i].ShadowedBy == "" {
			return &set.view.Clusters[i]
		}
	}
	return nil
}

// checkSameFile refuses a cluster or user whose definition in effect is not in source's file.
func (set *kubeconfigEditSet) checkSameFile(kind, name string, source *kubeconfigSource) error {
	if !validEntryName(name) {
		return editError(editNameInvalid, "%q is not a %s name.", name, kind)
	}
	inEffect := ""
	for _, file := range set.definitionsOf(kind, name) {
		if file.shadowedBy == "" {
			inEffect = file.file
		}
	}
	switch inEffect {
	case "":
		return editError(editNotFound, "%s %q is not defined.", kind, name)
	case source.view.Path:
		return nil
	}
	return editError(editOtherFile, "%s %q is defined in another file; a context may only use this file's.", kind, name)
}

type definition struct {
	file, shadowedBy string
}

// definitionsOf lists the definitions of a cluster or user name.
func (set *kubeconfigEditSet) definitionsOf(kind, name string) []definition {
	var definitions []definition
	if kind == kindCluster {
		for _, c := range set.view.Clusters {
			if c.Name == name {
				definitions = append(definitions, definition{c.File, c.ShadowedBy})
			}
		}
		return definitions
	}
	for _, u := range set.view.Users {
		if u.Name == name {
			definitions = append(definitions, definition{u.File, u.ShadowedBy})
		}
	}
	return definitions
}

// editable refuses a file the editor must not write.
func (set *kubeconfigEditSet) editable(source *kubeconfigSource) error {
	view := source.view
	switch {
	case !view.Exists:
		return editError(editFileChanged, "%s is no longer there.", view.Label)
	case source.config == nil:
		return editError(editFileInvalid, "%s does not load.", view.Label)
	case view.Unsupported != "":
		return editError(editFileUnsupported, "%s %s.", view.Label, view.Unsupported)
	case view.DuplicateOf != "" || set.duplicated(view.Path):
		return editError(editFileDuplicated, "%s is listed twice (through a link).", view.Label)
	case !view.Writable:
		return editError(editReadOnly, "%s cannot be written.", view.Label)
	}
	return nil
}

// duplicated reports a later entry of the list that is the file at path.
func (set *kubeconfigEditSet) duplicated(path string) bool {
	for _, source := range set.sources {
		if source.view.DuplicateOf == path {
			return true
		}
	}
	return false
}

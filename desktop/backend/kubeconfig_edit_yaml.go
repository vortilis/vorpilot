// kubeconfig_edit_yaml.go — the kubeconfig page's edits of one file's YAML:
// rename a context, delete a context, cluster or user, set or clear a
// context's cluster, user or namespace, set current-context, append a context;
// and the add-from-cloud wizard's: append a whole entry of any kind.
//
// The file is edited as a YAML tree (kyaml's yaml.v3 nodes), not re-encoded
// from client-go's Config: comments, key order, flow style, quoting, long
// base64 lines and fields client-go does not know stay as they were (kubectl's
// own write drops comments and reorders keys). Sequences keep the original's
// indent style; CRLF line ends are turned to LF for the edit and back. What
// the encoder still changes — blank lines, ---, a BOM, spacing before a line's
// comment, 4-space indents, a folded scalar's layout — loses no data; the
// edit's result is checked against the expected Config before it is written
// (kubeconfig_edit.go).
//
// A scalar is changed in place, keeping its line comment. A value YAML 1.1
// would read as something other than a string (yes, no, 123, 1e3, null, ~)
// is double-quoted: client-go reads kubeconfig as YAML 1.1, where `yes` is a
// boolean and a context named so would not load.
package backend

import (
	"errors"
	"strings"

	kyaml "sigs.k8s.io/kustomize/kyaml/yaml"
)

// errEntryNotFound: the file has no entry of that kind and name.
var errEntryNotFound = errors.New("entry not found")

// errNotAMapping: the file's top level is not a mapping.
var errNotAMapping = errors.New("not a kubeconfig mapping")

// minimalKubeconfig starts a file that holds nothing yet (empty, or comments only).
const minimalKubeconfig = "apiVersion: v1\nkind: Config\n"

// kubeconfigListKeys are the top-level lists of each kind of entry.
var kubeconfigListKeys = map[string]string{kindContext: "contexts", kindCluster: "clusters", kindUser: "users"}

// kubeconfigDocument is one kubeconfig file under edit.
type kubeconfigDocument struct {
	document *kyaml.Node // the DocumentNode
	root     *kyaml.Node // its top-level mapping
	style    string      // sequence indent style of the original
	crlf     bool
}

// parseKubeconfigDocument reads data for editing. An empty file, or one of
// comments only, becomes a minimal kubeconfig that keeps the comments.
func parseKubeconfigDocument(data []byte) (*kubeconfigDocument, error) {
	text := string(data)
	crlf := strings.Contains(text, "\r\n")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !hasYAMLContent(text) {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += minimalKubeconfig
	}
	var document kyaml.Node
	if err := kyaml.NewDecoder(strings.NewReader(text)).Decode(&document); err != nil {
		return nil, err
	}
	if len(document.Content) != 1 || document.Content[0].Kind != kyaml.MappingNode {
		return nil, errNotAMapping
	}
	return &kubeconfigDocument{
		document: &document,
		root:     document.Content[0],
		style:    kyaml.DeriveSeqIndentStyle(text),
		crlf:     crlf,
	}, nil
}

// quoteForJSON double-quotes the plain strings under node: the ones an edit
// added to a JSON file, where every string — keys included — is quoted
// (its own strings already are; numbers, booleans and null stay bare).
func quoteForJSON(node *kyaml.Node) {
	quoted := kyaml.DoubleQuotedStyle | kyaml.SingleQuotedStyle | kyaml.LiteralStyle | kyaml.FoldedStyle
	if node.Kind == kyaml.ScalarNode && node.Tag == kyaml.NodeTagString && node.Style&quoted == 0 {
		node.Style = kyaml.DoubleQuotedStyle
	}
	for _, child := range node.Content {
		quoteForJSON(child)
	}
}

// hasYAMLContent reports a line that is neither blank nor a comment.
func hasYAMLContent(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") && trimmed != "---" {
			return true
		}
	}
	return false
}

// bytes writes the document back in the original's sequence style and line
// ends; a JSON file (a flow-style top level) gets its new strings quoted.
func (d *kubeconfigDocument) bytes() ([]byte, error) {
	if d.root.Style&kyaml.FlowStyle != 0 {
		quoteForJSON(d.root)
	}
	out, err := kyaml.MarshalWithOptions(d.document, &kyaml.EncoderOptions{SeqIndent: kyaml.SequenceIndentStyle(d.style)})
	if err != nil {
		return nil, err
	}
	if d.crlf {
		out = []byte(strings.ReplaceAll(string(out), "\n", "\r\n"))
	}
	return out, nil
}

// renameContext renames context from to to.
func (d *kubeconfigDocument) renameContext(from, to string) error {
	entry, _ := d.findEntry(kindContext, from)
	if entry == nil {
		return errEntryNotFound
	}
	setMapString(entry, "name", to)
	return nil
}

// deleteEntry removes the entry of kind named name. The comments yaml.v3
// hangs on it from around it — a commented-out older entry, a section's
// heading above it — are not its own: they move to the entry that follows,
// else to the one before, else above the list's key.
func (d *kubeconfigDocument) deleteEntry(kind, name string) error {
	entry, index := d.findEntry(kind, name)
	if entry == nil {
		return errEntryNotFound
	}
	key := kubeconfigListKeys[kind]
	list := mapValue(d.root, key)
	around := joinComments(entry.HeadComment, entry.FootComment)
	list.Content = append(list.Content[:index], list.Content[index+1:]...)
	switch {
	case around == "":
	case index < len(list.Content):
		next := list.Content[index]
		next.HeadComment = joinComments(around, next.HeadComment)
	case index > 0:
		previous := list.Content[index-1]
		previous.FootComment = joinComments(previous.FootComment, around)
	default:
		keyNode := mapKey(d.root, key)
		keyNode.HeadComment = joinComments(keyNode.HeadComment, around)
	}
	return nil
}

// joinComments joins comment blocks, skipping empty ones.
func joinComments(blocks ...string) string {
	var kept []string
	for _, block := range blocks {
		if block != "" {
			kept = append(kept, block)
		}
	}
	return strings.Join(kept, "\n")
}

// setContextField sets key (cluster, user, namespace) of context name; an
// empty value removes the key.
func (d *kubeconfigDocument) setContextField(name, key, value string) error {
	entry, _ := d.findEntry(kindContext, name)
	if entry == nil {
		return errEntryNotFound
	}
	context := mapValue(entry, "context")
	if context == nil {
		context = &kyaml.Node{Kind: kyaml.MappingNode, Tag: kyaml.NodeTagMap}
		setMapValue(entry, "context", context)
	} else if context.Kind != kyaml.MappingNode {
		resetNode(context, kyaml.MappingNode, kyaml.NodeTagMap) // context: null
	}
	if value == "" {
		removeMapKey(context, key)
		return nil
	}
	setMapString(context, key, value)
	return nil
}

// setCurrentContext sets current-context to name ("" writes an empty one, as kubectl does).
func (d *kubeconfigDocument) setCurrentContext(name string) {
	setMapString(d.root, "current-context", name)
}

// appendContext adds a context, in kubectl's key order (context, then name).
func (d *kubeconfigDocument) appendContext(name, cluster, user, namespace string) {
	context := &kyaml.Node{Kind: kyaml.MappingNode, Tag: kyaml.NodeTagMap}
	setMapString(context, "cluster", cluster)
	if user != "" {
		setMapString(context, "user", user)
	}
	if namespace != "" {
		setMapString(context, "namespace", namespace)
	}
	entry := &kyaml.Node{Kind: kyaml.MappingNode, Tag: kyaml.NodeTagMap}
	setMapValue(entry, "context", context)
	setMapString(entry, "name", name)
	list := d.ensureList(kindContext)
	list.Content = append(list.Content, entry)
}

// appendEntry adds entry, a whole named entry (its name and its cluster, user
// or context), to kind's list.
func (d *kubeconfigDocument) appendEntry(kind string, entry *kyaml.Node) {
	list := d.ensureList(kind)
	list.Content = append(list.Content, entry)
}

// findEntry returns the entry of kind named name and its index in its list.
func (d *kubeconfigDocument) findEntry(kind, name string) (*kyaml.Node, int) {
	list := mapValue(d.root, kubeconfigListKeys[kind])
	if list == nil || list.Kind != kyaml.SequenceNode {
		return nil, -1
	}
	for index, entry := range list.Content {
		if entry.Kind != kyaml.MappingNode {
			continue
		}
		if value := mapValue(entry, "name"); value != nil && value.Value == name {
			return entry, index
		}
	}
	return nil, -1
}

// ensureList returns kind's list as a block sequence, creating it, or turning
// `contexts: null`, `contexts:` and a flow `[]` into one (kubectl writes
// `contexts: null` in a new file).
func (d *kubeconfigDocument) ensureList(kind string) *kyaml.Node {
	key := kubeconfigListKeys[kind]
	list := mapValue(d.root, key)
	switch {
	case list == nil:
		list = &kyaml.Node{Kind: kyaml.SequenceNode, Tag: kyaml.NodeTagSeq}
		setMapValue(d.root, key, list)
	case list.Kind != kyaml.SequenceNode:
		resetNode(list, kyaml.SequenceNode, kyaml.NodeTagSeq)
	default:
		list.Style &^= kyaml.FlowStyle
	}
	return list
}

// mapKey returns the key node of key in mapping, nil when absent.
func mapKey(mapping *kyaml.Node, key string) *kyaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i]
		}
	}
	return nil
}

// mapValue returns the value of key in mapping, nil when absent.
func mapValue(mapping *kyaml.Node, key string) *kyaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// setMapValue sets key to value, replacing its value in place or appending the pair.
func setMapValue(mapping *kyaml.Node, key string, value *kyaml.Node) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = value
			return
		}
	}
	mapping.Content = append(mapping.Content,
		&kyaml.Node{Kind: kyaml.ScalarNode, Tag: kyaml.NodeTagString, Value: key}, value)
}

// setMapString sets key to the string value; an existing scalar is changed in
// place, keeping its comments and quoting.
func setMapString(mapping *kyaml.Node, key, value string) {
	if existing := mapValue(mapping, key); existing != nil && existing.Kind == kyaml.ScalarNode {
		setScalarString(existing, value)
		return
	}
	node := &kyaml.Node{Kind: kyaml.ScalarNode}
	setScalarString(node, value)
	setMapValue(mapping, key, node)
}

// removeMapKey removes key and its value.
func removeMapKey(mapping *kyaml.Node, key string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content = append(mapping.Content[:i], mapping.Content[i+2:]...)
			return
		}
	}
}

// setScalarString makes node the string value, double-quoting a value YAML
// 1.1 would read as another type unless the node is quoted already.
func setScalarString(node *kyaml.Node, value string) {
	node.Value = value
	node.Tag = kyaml.NodeTagString
	quoted := node.Style&(kyaml.DoubleQuotedStyle|kyaml.SingleQuotedStyle) != 0
	if !quoted && needsQuotes(value) {
		node.Style = kyaml.DoubleQuotedStyle
	}
}

// needsQuotes reports a value a plain YAML 1.1 or 1.2 scalar would not read as a string.
func needsQuotes(value string) bool {
	return value == "" || kyaml.IsValueNonString(value) ||
		kyaml.IsYaml1_1NonString(&kyaml.Node{Kind: kyaml.ScalarNode, Value: value})
}

// resetNode turns a scalar (null, empty) into an empty node of kind, keeping its comments.
func resetNode(node *kyaml.Node, kind kyaml.Kind, tag string) {
	node.Kind, node.Tag, node.Value, node.Style, node.Content = kind, tag, "", 0, nil
}

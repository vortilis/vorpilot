// kubeconfig_view_files.go — what the kubeconfig page needs to know of a
// file before it may offer to edit it: the hash of the bytes it showed (an
// edit is refused when the file changed since), whether the file and its
// directory can be written (a rename would replace even a read-only file),
// whether its YAML is something the editor rewrites faithfully (one document,
// no anchors or aliases), and whether the same file stands twice in the list
// (through a symbolic link): its "overridden" twin would be the file itself.
package backend

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	kyaml "sigs.k8s.io/kustomize/kyaml/yaml"
)

// Reasons a file is shown but not edited.
const (
	unsupportedDocuments = "holds more than one YAML document"
	unsupportedAnchors   = "uses YAML anchors or aliases"
	unsupportedSyntax    = "is not YAML the editor can read"
)

// fileHash is the hex sha256 of data: what an edit compares the file with.
func fileHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// unsupportedReason tells why the editor would not rewrite data faithfully:
// it keeps one document only, and moving or deleting an anchored node breaks
// its aliases. "" when data can be edited.
func unsupportedReason(data []byte) string {
	decoder := kyaml.NewDecoder(bytes.NewReader(data))
	documents := 0
	for {
		var node kyaml.Node
		err := decoder.Decode(&node)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return unsupportedSyntax
		}
		if emptyDocument(&node) {
			continue // a trailing "---" opens a document that holds nothing
		}
		documents++
		if documents > 1 {
			return unsupportedDocuments
		}
		if hasAnchors(&node) {
			return unsupportedAnchors
		}
	}
	return ""
}

// emptyDocument reports a document with no content, or only null.
func emptyDocument(node *kyaml.Node) bool {
	if len(node.Content) == 0 {
		return true
	}
	content := node.Content[0]
	return content.Kind == kyaml.ScalarNode && content.Tag == kyaml.NodeTagNull
}

// hasAnchors reports an anchor or an alias anywhere under node.
func hasAnchors(node *kyaml.Node) bool {
	if node.Anchor != "" || node.Kind == kyaml.AliasNode {
		return true
	}
	for _, child := range node.Content {
		if hasAnchors(child) {
			return true
		}
	}
	return false
}

// fileWritable reports whether path's file (a link's target) and its
// directory can be written: the edit writes a temporary file next to it and
// renames it over.
func fileWritable(path string) bool {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	return pathWritable(target) && pathWritable(filepath.Dir(target))
}

// markDuplicates names, on a later entry of the list, the earlier entry that
// is the same file: by the file's identity (os.SameFile: device and inode, or
// Windows' file index), so a symbolic link, another letter case on a
// case-insensitive volume, a firmlink or a hard link are all caught.
func markDuplicates(sources []*kubeconfigSource) {
	type seenFile struct {
		path string
		info os.FileInfo
	}
	var seen []seenFile
	for _, source := range sources {
		info, err := os.Stat(source.view.Path)
		if err != nil {
			continue
		}
		for _, earlier := range seen {
			if os.SameFile(earlier.info, info) {
				source.view.DuplicateOf = earlier.path
				break
			}
		}
		if source.view.DuplicateOf == "" {
			seen = append(seen, seenFile{source.view.Path, info})
		}
	}
}

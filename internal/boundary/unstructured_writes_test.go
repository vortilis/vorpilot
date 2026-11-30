// unstructured_writes_test.go holds the rule on shared cache objects: objects
// held by informer caches are read-only (the contract of
// ManagedInformer.GetIndexer()), and a write to one is a `concurrent map read
// and map write` crash waiting for load. Production Go must not write
// `*unstructured.Unstructured.Object` or call its mutators outside the approved
// sites below, each of which edits an object nobody else can see yet. The
// check is textual and conservative: a mutation provably on a private copy
// goes into its own small file, and that file joins the list.
package boundary

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// unstructuredWrite matches writes to an object's map and its mutators.
// The first form also catches nested writes (`u.Object["spec"].(map[string]any)["replicas"] = 3`)
// and a value on the next line, never a comparison (`==`).
var unstructuredWrite = regexp.MustCompile(`\.Object\[".+"\]\s*=(?:[^=]|$)` +
	`|unstructured\.(?:SetNestedField|SetNestedSlice|SetNestedStringSlice|SetNestedStringMap|SetNestedMap|RemoveNestedField)\(` +
	`|\.(?:SetLabels|SetAnnotations|SetName|SetNamespace|SetOwnerReferences)\(`)

// approvedUnstructuredWrites are path prefixes whose writes touch only fresh
// objects: the apply, delete and scale paths build them from user input, and
// the list trim edits entries just decoded, before anything else holds them.
var approvedUnstructuredWrites = []string{
	"internal/core/operations/",
	"internal/kubernetes/informer/list_trim.go",
}

func TestCore_NoWritesToSharedUnstructured(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var hits []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			// The overlay is a link WalkDir does not follow; an extension checks its own tree.
			if name == "node_modules" || name == "vendor" || name == "testdata" || name == "mocks" ||
				rel == "gen" || (strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		for _, approved := range approvedUnstructuredWrites {
			if strings.HasPrefix(rel, approved) {
				return nil
			}
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for number := 1; scanner.Scan(); number++ {
			if line := scanner.Text(); unstructuredWrite.MatchString(line) {
				hits = append(hits, rel+":"+strconv.Itoa(number)+": "+strings.TrimSpace(line))
			}
		}
		return scanner.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Errorf("writes to *unstructured.Unstructured outside the approved sites %v — objects held by informer "+
			"caches are shared and read-only: copy before changing, or move a write on a private copy into "+
			"its own file and approve it:\n%s", approvedUnstructuredWrites, strings.Join(hits, "\n"))
	}
}

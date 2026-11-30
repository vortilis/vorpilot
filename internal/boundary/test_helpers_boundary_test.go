// test_helpers_boundary_test.go pins that the core's exported test helpers
// stay out of its production code: the ForTesting registries serve fixed
// bindings — wired into a real process, they would grant access nothing
// decided. They live in non-test files only so tests of other packages can use
// them. An extension pins the same for its own production code.
package boundary

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// testHelpers are the helpers and the files allowed to declare them.
var testHelpers = map[string]string{
	"NewGrantedRegistryForTesting":        "internal/kubernetes/access/testing_helpers.go",
	"NewMutableGrantedRegistryForTesting": "internal/kubernetes/access/testing_helpers.go",
}

func TestCore_TestHelpersStayOutOfProduction(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var naming []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			// WalkDir does not follow the overlay symlink (internal/enterprise).
			if name := entry.Name(); name == "vendor" || name == "gen" || name == "node_modules" || (strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		for _, declaring := range testHelpers {
			if rel == declaring {
				return nil
			}
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if ident, ok := node.(*ast.Ident); ok {
				if _, helper := testHelpers[ident.Name]; helper {
					naming = append(naming, rel+": "+ident.Name)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(naming) > 0 {
		t.Errorf("core production code uses test helpers: %v", naming)
	}
}

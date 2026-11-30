// context_callsites_test.go pins who may mark an informer identity: the mark
// switches the visibility gate off for a context, so a new
// caller of ContextWithInformerIdentity outside the informer package — or a
// new reader of IsInformerIdentity outside the gate — must be a deliberate
// change of this list, never a convenient way to set an identity. Likewise
// ContextWithVerifiedToken: only the OIDC guard sets a verified token's
// identity. The guard lives in an extension (pinned by
// its own test there), so nothing in the core may call it. The walk does not
// follow the internal/enterprise overlay symlink.
package identity

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInformerIdentity_CallSites(t *testing.T) {
	allowed := map[string][]string{
		"ContextWithInformerIdentity": {
			"internal/kubernetes/informer/identity.go",
			"internal/kubernetes/informer/pool_revive.go",
		},
		"IsInformerIdentity":       {"internal/kubernetes/access_gate.go"},
		"ContextWithVerifiedToken": {},
		// Tests only: production code gets a verified identity from the guard.
		"ContextWithVerifiedIdentity": {},
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string][]string{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); name == "vendor" || name == "gen" || name == "node_modules" || (strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		ast.Inspect(file, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == "identity" {
				if _, pinned := allowed[selector.Sel.Name]; pinned {
					found[selector.Sel.Name] = append(found[selector.Sel.Name], filepath.ToSlash(rel))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range allowed {
		got := slices.Compact(slices.Sorted(slices.Values(found[name])))
		if !slices.Equal(got, want) {
			t.Errorf("identity.%s is used in %v, want exactly %v: an informer identity switches the visibility gate off, a verified token's identity is the guard's", name, got, want)
		}
	}
}

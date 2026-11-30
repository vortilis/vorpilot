// session_identity_boundary_test.go pins that the core records who created a
// session and decides nothing about it: a session owner is the verified user
// and its groups, and neither the session package nor the visibility vocabulary
// (clusteraccess) declares an admin flag — whom a policy exempts is an
// extension's decision, made from the owner's groups.
package boundary

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vortilis.com/vorpilot/internal/core/session"
)

func TestSessionOwner_IsTheVerifiedUserAndGroupsOnly(t *testing.T) {
	var fields []string
	for _, field := range reflect.VisibleFields(reflect.TypeOf(session.Owner{})) {
		fields = append(fields, field.Name)
	}
	if strings.Join(fields, ",") != "User,Groups" {
		t.Errorf("session.Owner fields = %v, want [User Groups]", fields)
	}
}

// adminFields are the field names of an admin decision.
var adminFields = map[string]bool{"Admin": true, "IsAdmin": true}

func TestCore_NoAdminFieldInSessionsOrVisibility(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, dir := range []string{"internal/core/session", "internal/clusteraccess"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, filepath.Join(root, dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(file, func(node ast.Node) bool {
				structType, ok := node.(*ast.StructType)
				if !ok {
					return true
				}
				for _, field := range structType.Fields.List {
					for _, ident := range field.Names {
						if adminFields[ident.Name] {
							found = append(found, dir+"/"+name+":"+itoa(fset.Position(ident.Pos()).Line)+": "+ident.Name)
						}
					}
				}
				return true
			})
		}
	}
	if len(found) > 0 {
		t.Errorf("an admin decision is declared in the core (an extension decides it from the owner's groups):\n  %s",
			strings.Join(found, "\n  "))
	}
}

// caller_identity_boundary_test.go pins that the open core never makes a
// request act as someone else: it writes no impersonation into a client
// config. Acting as the caller of a request is an extension's caller
// credential (kubernetes.CallerCredential), which the core only asks; a
// kubeconfig user's own `as:` reaches client-go untouched, so the core may read
// impersonation (auth failure classification, client caching, the cluster
// fingerprint) but never write it.
//
// The scan covers the core's production code (no tests, no generated code; the
// overlay link to an extension is not followed) and matches by selector name,
// whatever the package alias: an ImpersonationConfig literal, an
// `Impersonate:` key in any composite literal, an assignment to Impersonate (or
// a field of it) or to the clientcmd ImpersonateGroups/UID/UserExtra fields, a
// call of NewImpersonatingRoundTripper, and the Impersonate-* header names.
//
// It also pins that the core names none of the synthetic users only an
// extension acts as: the extension's review backend recognises its own.
package boundary

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// impersonationFields are the client-config fields that carry whom a request
// acts as.
var impersonationFields = map[string]bool{
	"Impersonate": true, "ImpersonateGroups": true, "ImpersonateUID": true, "ImpersonateUserExtra": true,
}

// impersonationHeaderPrefix starts (in any case: HTTP header names are
// case-insensitive) every header that makes a request act as someone else.
const impersonationHeaderPrefix = "impersonate-"

// impersonationHeaderConstants are client-go's names of those headers.
var impersonationHeaderConstants = map[string]bool{
	"ImpersonateUserHeader": true, "ImpersonateGroupHeader": true, "ImpersonateUIDHeader": true,
	"ImpersonateUserExtraHeaderPrefix": true,
}

func TestCore_WritesNoCallerIdentity(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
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
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, write := range callerIdentityWrites(fset, file) {
			writes = append(writes, rel+":"+write)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) > 0 {
		t.Errorf("the core writes a caller identity (an extension's caller credential does that):\n  %s",
			strings.Join(writes, "\n  "))
	}
}

// extensionIdentityNames: the synthetic users an extension acts as (its
// review user, the user its shared informers read as) and the group prefix it
// impersonates with all start with the extension's prefix; the core names
// none of them (the extension's review backend and grant source recognise
// their own).
var extensionIdentityNames = []string{"vorpilot:"}

func TestCore_NamesNoExtensionIdentity(t *testing.T) {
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
			if name := entry.Name(); name == "vendor" || name == "gen" || name == "node_modules" || (strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, name := range extensionIdentityNames {
			if strings.Contains(string(source), name) {
				rel, _ := filepath.Rel(root, path)
				naming = append(naming, filepath.ToSlash(rel)+": "+name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(naming) > 0 {
		t.Errorf("the core names an extension's identity:\n  %s", strings.Join(naming, "\n  "))
	}
}

// callerIdentityWrites lists, as "line: what", every write of a caller
// identity in file.
func callerIdentityWrites(fset *token.FileSet, file *ast.File) []string {
	var writes []string
	report := func(node ast.Node, what string) {
		writes = append(writes, itoa(fset.Position(node.Pos()).Line)+": "+what)
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.CompositeLit:
			if namesImpersonationConfig(n.Type) {
				report(n, "ImpersonationConfig literal")
			}
			for _, elt := range n.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok && impersonationFields[key.Name] {
						report(kv, key.Name+": in a composite literal")
					}
				}
			}
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				if field := writtenImpersonationField(lhs); field != "" {
					report(n, "assignment to "+field)
				}
			}
		case *ast.UnaryExpr:
			// A pointer to the field writes through it (p := &cfg.Impersonate).
			if n.Op == token.AND {
				if field := writtenImpersonationField(n.X); field != "" {
					report(n, "pointer to "+field)
				}
			}
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "NewImpersonatingRoundTripper" {
				report(n, "NewImpersonatingRoundTripper")
			}
		case *ast.SelectorExpr:
			if impersonationHeaderConstants[n.Sel.Name] {
				report(n, "header "+n.Sel.Name)
			}
		case *ast.BasicLit:
			if n.Kind == token.STRING && strings.Contains(strings.ToLower(n.Value), impersonationHeaderPrefix) {
				report(n, "header "+n.Value)
			}
		}
		return true
	})
	return writes
}

// TestCallerIdentityWrites_Detects: every form of a write is caught, reads are
// not.
func TestCallerIdentityWrites_Detects(t *testing.T) {
	const source = `package p

func writes(c *rest.Config, a *api.AuthInfo) {
	c.Impersonate = rest.ImpersonationConfig{UserName: "u"}
	c.Impersonate.Groups = nil
	a.ImpersonateGroups = nil
	_ = rest.Config{Impersonate: x}
	_ = transport.NewImpersonatingRoundTripper(cfg, rt)
	req.Header.Set("Impersonate-User", "u")
	req.Header.Set(transport.ImpersonateGroupHeader, "g")
	req.Header.Add("impersonate-uid", "1")
	p := &c.Impersonate
	_ = []rest.ImpersonationConfig{{UserName: "u"}}
}

func reads(c *rest.Config, a *api.AuthInfo) (string, int) {
	user := c.Impersonate.UserName
	n := len(a.ImpersonateGroups)
	c.Host = user
	return user, n
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := callerIdentityWrites(fset, file)
	want := []string{
		"4: assignment to Impersonate", "4: ImpersonationConfig literal",
		"5: assignment to Impersonate", "6: assignment to ImpersonateGroups",
		"7: Impersonate: in a composite literal", "8: NewImpersonatingRoundTripper",
		`9: header "Impersonate-User"`, "10: header ImpersonateGroupHeader", `11: header "impersonate-uid"`,
		"12: pointer to Impersonate", "13: ImpersonationConfig literal",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("writes =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// namesImpersonationConfig reports whether a literal's type is an
// ImpersonationConfig or holds them (a slice, array, map or pointer of them,
// whose elements may be written with their type omitted).
func namesImpersonationConfig(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		return e.Sel.Name == "ImpersonationConfig"
	case *ast.ArrayType:
		return namesImpersonationConfig(e.Elt)
	case *ast.MapType:
		return namesImpersonationConfig(e.Value)
	case *ast.StarExpr:
		return namesImpersonationConfig(e.X)
	}
	return false
}

// writtenImpersonationField names the impersonation field an assignment's
// left-hand side writes (directly or a field of it: x.Impersonate.UserName),
// or "".
func writtenImpersonationField(expr ast.Expr) string {
	for {
		switch e := expr.(type) {
		case *ast.SelectorExpr:
			if impersonationFields[e.Sel.Name] {
				return e.Sel.Name
			}
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.ParenExpr:
			expr = e.X
		default:
			return ""
		}
	}
}

// itoa avoids strconv for one line number.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for ; n > 0; n /= 10 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
	}
	return string(digits)
}

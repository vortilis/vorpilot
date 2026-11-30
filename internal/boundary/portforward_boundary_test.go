// portforward_boundary_test.go pins the hub port-forward boundary of the open
// core. The control plane — the authority client, policy cache,
// consumer, service and their listener — lives in an extension and comes back
// through app.PortForwardProvider. The test fails if a moved package or file is
// re-created here, if core code serves or dials the authority again, or if
// core code enables remote port-forward itself: only the extension installs
// the remote service (SessionService.SetRemotePortForward), and only the remote
// session manager (the extension's remotepf) becomes the session manager's owner
// of external sessions. The data plane moved too: its packages, the
// SCOUT_PF_* settings (no production string names one), the scout-pf role and
// allowlist must not come back; the private authority protocol is the
// extension's (extension_protocols_test.go). The frontend's half moved as well:
// no production code of the core — Go, proto or frontend —
// names vorpf, the extension's helper.
package boundary

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// removedPortForwardControlPlane moved to an extension (pfauthority, the
// authority listener) or dissolved into core/session (pfcontract).
var removedPortForwardControlPlane = []string{
	"internal/pfauthority",
	"internal/pfcontract",
	"internal/server/authority.go",
	// The data plane, its settings and the scout-pf allowlist.
	"internal/core/remotepf",
	"internal/service/remoteportforward",
	"internal/auth",
	"internal/config/portforward_runtime.go",
	"internal/server/role_gate.go",
}

// controlPlaneCalls are what only the control plane calls, with the one core
// file allowed to (empty: none).
var controlPlaneCalls = map[string]string{
	"RegisterPortForwardAuthorityServiceServer": "",
	"NewPortForwardAuthorityServiceClient":      "",
	"SetRemotePortForward":                      "",
	"SetExternalSessions":                       "",
}

func TestPortForwardControlPlane_NotInTheCore(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range removedPortForwardControlPlane {
		if _, err := os.Stat(filepath.Join(root, path)); err == nil {
			t.Errorf("%s exists in the core — hub port-forward's control plane belongs to an extension", path)
		}
	}

	var unexpected []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			// WalkDir does not follow the overlay symlink (internal/enterprise);
			// gen holds the generated stubs that define these names.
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
		rel = filepath.ToSlash(rel)
		ast.Inspect(file, func(node ast.Node) bool {
			// The SCOUT_PF_* settings are the extension's (pfconfig): a loader
			// brought back under another file name still names them.
			if lit, ok := node.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "SCOUT_PF_") {
				unexpected = append(unexpected, rel+": reads SCOUT_PF_*")
				return true
			}
			// scout-pf's role is the extension's too (pfconfig.Role): the core knows it
			// only as a role an extension claims (app.AppRoleProvider).
			if lit, ok := node.(*ast.BasicLit); ok && lit.Kind == token.STRING && (lit.Value == `"port-forward"` || lit.Value == `"scout-pf"`) {
				unexpected = append(unexpected, rel+": names the scout-pf role")
				return true
			}
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if allowed, watched := controlPlaneCalls[selector.Sel.Name]; watched && rel != allowed {
				unexpected = append(unexpected, rel+": "+selector.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(unexpected) > 0 {
		t.Errorf("core code doing the control plane's work: %v — it belongs to an extension (app.PortForwardProvider)", unexpected)
	}
}

// vorpfScanned are the source files TestCore_NamesNoVorpf reads.
var vorpfScanned = []string{".go", ".proto", ".ts", ".vue", ".html", ".css", ".json"}

// TestCore_NamesNoVorpf: the core's production code — Go, proto and the
// frontend — never names vorpf, an extension's port-forward helper:
// handing a remote session over and everything said about the helper come
// through the extension's seams (extensions/types.ts portForward). Tests,
// generated code, build output and historical docs are not read.
func TestCore_NamesNoVorpf(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	// The extension's frontend laid in as src/enterprise: a symlink WalkDir does not
	// follow, or a real copy during the web build — skipped by its path.
	overlay := filepath.Join(root, "frontend", "src", "enterprise")
	var naming []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if path == overlay || name == "node_modules" || strings.HasPrefix(name, "dist") || name == "gen" ||
				name == "__tests__" || name == "test" || name == "testdata" || name == "docs" || name == "vendor" ||
				(strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, "_test.go") || !slices.Contains(vorpfScanned, filepath.Ext(path)) {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(strings.ToLower(string(content)), "vorpf") {
			rel, _ := filepath.Rel(root, path)
			naming = append(naming, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(naming) > 0 {
		t.Errorf("core files naming vorpf: %v — the helper is an extension's (extensions/types.ts portForward)", naming)
	}
}

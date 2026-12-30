// licensing_importers_test.go pins the licensing boundary of the open core.
// Licensing lives in an extension: the core takes neutral hooks — the
// License seam (app.LicenseProvider), the Impersonator, the server's
// DeploymentPolicy, MetaService's LicenseDiagnostics — and has no licensing
// package of its own (hub port-forward's license view went to the extension with its
// control plane, portforward_boundary_test.go). The test guards the two ways that
// could quietly come back: a licensing package re-created in the core, and a core
// file importing the extension overlay (internal/enterprise), which a core checkout
// without the overlay cannot build.
package boundary

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// removedLicensingDirs moved to an extension (licensing, buildsecrets,
// fingerprint) or were Desktop licensing left over once Desktop became free (devicekey).
var removedLicensingDirs = []string{
	"internal/licensing",
	"internal/buildsecrets",
	"pkg/fingerprint",
	"pkg/devicekey",
}

const enterpriseImportPrefix = "vortilis.com/vorpilot/internal/enterprise"

func TestLicensing_NotInTheCore(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range removedLicensingDirs {
		if _, err := os.Stat(filepath.Join(root, dir)); err == nil {
			t.Errorf("%s exists in the core — licensing belongs to VorPilot Server", dir)
		}
	}

	var unexpected []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			// WalkDir does not follow the overlay symlink (internal/enterprise), so
			// only the core's own files are read.
			if name := entry.Name(); name == "vendor" || name == "gen" || name == "node_modules" || (strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			importPath, _ := strconv.Unquote(spec.Path.Value)
			if importPath == enterpriseImportPrefix || strings.HasPrefix(importPath, enterpriseImportPrefix+"/") {
				rel, _ := filepath.Rel(root, path)
				unexpected = append(unexpected, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(unexpected) > 0 {
		t.Errorf("core files importing VorPilot Server's overlay: %v — the core takes a neutral hook instead", unexpected)
	}
}

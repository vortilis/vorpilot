// core_tree_test.go pins what the open core's tree holds: code, its build and
// the tests of its code. Documentation, the maintainers' instructions and
// tools, and stale runners do not come back: the instructions and tools may
// sit in a working tree only as links (an extension's overlay), never as files
// of this repository. Markdown is allowed only where it documents code that a
// reader of that directory needs (the patch log of a vendored fork), and for the
// files a public repository carries at its root (README, policies, changelog).
package boundary

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// removedFromTheCore never return as files or directories of the core.
var removedFromTheCore = []string{
	"docs",
	"test", // the integration suites, run against real clusters, and the load-test runner
	"integration_test.go",
	"cmd/scout/performance_loadtest.go",
	"scripts/LOGGING-MIGRATION-GUIDE.md",
	"scripts/migrate-logging-simple.py",
	"scripts/cleanup-git-history.sh",
	"scripts/add_user_k8s.sh",
	"desktop/scripts/checksig",              // release signing belongs to the release tooling
	"desktop/scripts/generate-icons.py",     // a one-off; the icons are committed
	"desktop/scripts/notices-site-map.json", // the website's curation of the notices
	// One Makefile builds for this machine; no build tiers, no cross-platform
	// container builds (Wails builds the app, the image Dockerfiles the server).
	"desktop/Makefile",
	"desktop/build/linux",
	"desktop/build/windows/Dockerfile.amd64",
	"desktop/build/windows/build.sh",
	"internal/config/build_env_default.go",
	"internal/config/build_env_production.go",
	"frontend/src/components/EnvironmentBanner.vue",
}

// maintainerOnly may exist in a working tree, but only as a link.
var maintainerOnly = []string{
	"CLAUDE.md",
	"AGENTS.md",
	"CONSTRAINTS.md",
	"frontend/CONSTRAINTS.md",
	".claude",
	".env.example",
	"scripts/audit",
}

// overlayLinks are the only links a working tree of the core may hold: an
// extension's trees and the maintainers' paths above. A committed link would
// pass the scans that skip links, so any other one fails.
var overlayLinks = append([]string{"internal/enterprise", "frontend/src/enterprise"}, maintainerOnly...)

// allowedMarkdown is the core's whole Markdown, by path from the root.
var allowedMarkdown = []string{
	"internal/kubernetes/execfork/PATCHES.md",
	// Building the Desktop app and running the Server CE demo (deploy/demo).
	"QUICKSTART.md",
	// The releases' notes: CI publishes each release's section, the Desktop app
	// shows its part (scripts/release-notes).
	"CHANGELOG.md",
	// The repository's front page and the policies a public repository carries.
	"README.md",
	"CONTRIBUTING.md",
	"SECURITY.md",
	// How to install Server CE, next to the chart and the demo. The release
	// packages it as the chart's README.md (helm show readme, chart catalogs);
	// traefik.md, the install of either edition with another Gateway API
	// controller, is not packaged, so the guides link it by its GitHub address.
	"deploy/docs/traefik.md",
	"deploy/docs/server-ce.md",
	// Where the guide of VorPilot Server went: older versions link its sections here.
	"deploy/docs/server.md",
}

func TestCore_CarriesOnlyCodeAndBuild(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range removedFromTheCore {
		if _, err := os.Lstat(filepath.Join(root, path)); err == nil {
			t.Errorf("%s exists in the core — it keeps only code, its build and the tests of its code", path)
		}
	}
	for _, path := range maintainerOnly {
		info, err := os.Lstat(filepath.Join(root, path))
		if err == nil && info.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("%s is a file of the core — maintainers' instructions and tools are linked in, never committed here", path)
		}
	}

	var markdown, links []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if name == "node_modules" || name == "vendor" || name == "gen" || name == "dist" || name == "dist-web" ||
				(strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		// WalkDir does not follow links; the overlay's are not the core's files.
		if entry.Type()&fs.ModeSymlink != 0 {
			if name != "node_modules" && !slices.Contains(overlayLinks, rel) {
				links = append(links, rel)
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(path), ".md") && !slices.Contains(allowedMarkdown, rel) {
			markdown = append(markdown, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(markdown) > 0 {
		t.Errorf("Markdown in the core outside the allowed list %v: %v — documentation does not live in this repository", allowedMarkdown, markdown)
	}
	if len(links) > 0 {
		t.Errorf("links in the core outside the overlay's paths: %v — the core holds no links of its own", links)
	}
}

// core_language_test.go pins the language of the core's sources: English only,
// and no references that make sense only inside the team that wrote them —
// issue numbers, plan labels (phases, stages, audit and review findings, risk
// and decision labels), internal documents, the maintainers' instruction files,
// "the owner" as the source of a rule, and the extension's name. Comments
// explain the code itself. Cyrillic stays only as test data in the files that
// exercise Unicode handling and keyboard layouts.
package boundary

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// languageScanned are the file kinds read: code, styles, scripts, docs and build files.
var languageScanned = []string{
	".go", ".proto", ".ts", ".vue", ".js", ".mjs", ".css", ".html", ".sh", ".yml", ".yaml", ".py",
	".md", ".json", ".nsi", ".nsh", ".plist", ".env", ".conf", ".tpl", ".names", ".cfg",
}

// languageScannedNames are files without a scanned extension that are read too.
var languageScannedNames = []string{"Makefile", ".gitignore", "go-toolchain", "NOTES.txt", ".helmignore", "LICENSE", "NOTICE"}

// languageSkipped are generated or third-party files that are not read.
var languageSkipped = []string{"package-lock.json", "frontend/public/sw.js"}

// unicodeTestData may hold Cyrillic: Unicode, keyboard-layout and encoding tests.
var unicodeTestData = []string{
	"frontend/src/lib/__tests__/layoutDetection.test.ts",
	"frontend/src/lib/__tests__/logsKeyboard.test.ts",
	"frontend/src/lib/__tests__/fnv1a.test.ts",
	"frontend/src/features/resources/utils/__tests__/shellPodRender.test.ts",
	"frontend/src/services/adapters/__tests__/adapter-utils.parseLsOutput.test.ts",
	"internal/core/resourceschema/extract_test.go",
}

// namesMaintainerFiles may name the maintainers' instruction files: the ignore
// patterns of the overlay's links and the tree test that allows them as links.
var namesMaintainerFiles = []string{".gitignore", "internal/boundary/core_tree_test.go"}

var (
	cyrillic   = regexp.MustCompile(`[\x{0400}-\x{04FF}]`)
	issueRef   = regexp.MustCompile(`\b(?:vorp|vorpilot|vorpilot-se|scout|vorpf|vsb)#\d+|\b[Ii]ssues? #\d+|\b[Ii]ssue \d{3,}|\(#\d+[),]|\bpre-#\d+|#\d+-shape`)
	bareNumber = regexp.MustCompile(`#\d{2,6}`)
	planLabel  = regexp.MustCompile(`\b(?:RCT|TASK)-\d+|\bWS\d\b|\b(?:OQ|AC|RV|NFR)-\w+|\bR-\d+\b|\bGuard \d\b|\bTrap-\d` +
		`|\b(?:re-)?audit (?:[A-Z]{1,2}-?\d|finding|doc)|\breview (?:[A-Z]{1,2}-?\d|pass)` +
		`|\b(?:Phase|Stage|Wave) \d|\bStage [A-Z]\b|\bVariant [A-Z]\b`)
	internalDoc = regexp.MustCompile(`_devdoc|_devroad|_scoutdoc|__spec_|docs/guides|docs/legacy|test/integration` +
		`|CONSTRAINTS §|\bTODO\.md\b|\broadmap\b|RELEASE\.md|deployment-modes-map`)
	maintainerFile = regexp.MustCompile(`CONSTRAINTS\.md|CLAUDE\.md|AGENTS\.md`)
	ownerRule      = regexp.MustCompile(`\(owner, \d{4}-\d{2}-\d{2}\)|\bowner(?:'s)? (?:decision|choice)|\bthe owner (?:decided|asked|wants|chose)`)
	// Whole words only: the hub's chart vorpilot-server is published under that name and
	// documented in the core; it is not the extension's repository.
	extensionName = regexp.MustCompile(`\bVorPilot SE\b|\bvorpilot-se\b`)
	cssColour     = regexp.MustCompile(`(?i)[\w-]*(?:color|background|border|fill|stroke|shadow|outline|foreground|cursor|selection)[\w-]*['"]?\s*:|srgb|oklch|rgba?\(`)
)

// bareIssueNumber reports a `#123` that reads as an issue number: not a colour
// (`'#264f78'`, `color: #000;`), an HTML entity, a URL fragment or `%#v`.
func bareIssueNumber(line string) bool {
	for _, loc := range bareNumber.FindAllStringIndex(line, -1) {
		var prev, next byte
		if loc[0] > 0 {
			prev = line[loc[0]-1]
		}
		if loc[1] < len(line) {
			next = line[loc[1]]
		}
		if isWordByte(prev) || strings.IndexByte("&/#%-", prev) >= 0 {
			continue // part of an identifier, entity, path or format verb
		}
		if isHexByte(next) || next == '_' {
			continue // a longer hex value or an identifier
		}
		if (prev == '\'' || prev == '"') && next == prev {
			continue // a quoted colour
		}
		if cssColour.MatchString(line) {
			continue // a colour in a style declaration
		}
		return true
	}
	return false
}

func isWordByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

func isHexByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

func TestCore_EnglishWithoutInternalReferences(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(root, "internal", "boundary", "core_language_test.go")
	var hits []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			// The forges' directories are read: workflows, CI scripts and the
			// public repository's templates are among its most visible text.
			forge := rel == ".github" || rel == ".gitea"
			if name == "node_modules" || name == "vendor" || name == "dist" || name == "dist-web" || name == "wailsjs" ||
				name == "testdata" || name == "coverage" || rel == "gen" || rel == "frontend/src/gen" ||
				rel == "internal/enterprise" || rel == "frontend/src/enterprise" || (strings.HasPrefix(name, ".") && path != root && !forge) {
				return filepath.SkipDir
			}
			return nil
		}
		scanned := slices.Contains(languageScanned, filepath.Ext(name)) || slices.Contains(languageScannedNames, name) ||
			strings.HasPrefix(name, "Dockerfile")
		if entry.Type()&fs.ModeSymlink != 0 || path == self || !scanned ||
			slices.Contains(languageSkipped, name) || slices.Contains(languageSkipped, rel) {
			return nil
		}
		boundaryData := strings.HasPrefix(rel, "internal/boundary/")
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for number := 1; scanner.Scan(); number++ {
			line := scanner.Text()
			var kinds []string
			if cyrillic.MatchString(line) && !slices.Contains(unicodeTestData, rel) {
				kinds = append(kinds, "Cyrillic")
			}
			if issueRef.MatchString(line) || bareIssueNumber(line) {
				kinds = append(kinds, "issue number")
			}
			if planLabel.MatchString(line) {
				kinds = append(kinds, "plan label")
			}
			if internalDoc.MatchString(line) || (maintainerFile.MatchString(line) && !slices.Contains(namesMaintainerFiles, rel)) {
				kinds = append(kinds, "internal document")
			}
			if ownerRule.MatchString(line) {
				kinds = append(kinds, "the owner as a rule")
			}
			// The boundary tests name the extension as data: what the core must not say.
			if extensionName.MatchString(line) && !boundaryData {
				kinds = append(kinds, "the extension's name")
			}
			if len(kinds) > 0 {
				hits = append(hits, rel+":"+strconv.Itoa(number)+" ("+strings.Join(kinds, ", ")+")")
			}
		}
		return scanner.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Errorf("%d lines in the core are not plain English without internal references — "+
			"translate them, or say what the reference meant in words:\n%s", len(hits), strings.Join(hits, "\n"))
	}
}

// core_language_test.go pins the language of the core's sources: English only,
// and no references that make sense only inside the team that wrote them —
// issue numbers, plan labels (phases, stages, audit and review findings, risk
// and decision labels, acceptance criteria), internal documents, the
// maintainers' instruction files, "the owner" as the source of a rule, the
// extension's name, the names the product had before, and British spelling: the
// sources and the texts are in American English. Comments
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
var languageScannedNames = []string{"Makefile", ".gitignore", "NOTES.txt", ".helmignore", "LICENSE", "NOTICE",
	"go-toolchain", "price-data", "release-notes", "upgrade-data", "webview2-setup"}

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
	issueRef   = regexp.MustCompile(`\b(?:vorp|vorpilot|vorpilot-se|scout|vorpf|vsb)#\d+|\b[Ii]ssues? #\d+|\b[Ii]ssue \d{3,}|\(#\d+[),]|\b[Pp]re-#\d+|#\d+-shape|\b(?i:see|closes?|fix(?:es)?) #\d+|\b(?i:bug)(?:[ -]#\d+|-\d+| \d{1,2})\b|\bissue(?:-\d| §)`)
	bareNumber = regexp.MustCompile(`#\d{2,6}`)
	planLabel  = regexp.MustCompile(`\b(?:RCT|TASK)-\d+|\bWS\d\b|\b(?:OQ|AC|RV|NFR)-\w+|\bR-\d+\b|\bGuard \d\b|\bTrap-\d` +
		`|\b[Aa]udit (?:[A-Z]{1,2}-?\d|finding|doc|fix|caught)|\b[Rr]eview (?:[A-Z]{1,2}-?\d|\d|pass)|\bpass-\d review` +
		`|\b(?:Phase|Stage|Wave) \d|\((?:phase|stage) \d|\b(?:Stage|Wave|Variant) [A-Z]\b|\bP[0-3]-\d\b|\bRM-[A-Z]\b` +
		`|\b[Dd]ecision [A-Z]\d|\b(?:spec|plan|pre)[ -]S\d|\b(?:Week|PHASE|TASK) \d|\bP[0-3](?:/P[0-3]| niche)\b` +
		`|\b(?:APPLY|PATCH|INV)-\d+\b|\bGAP[- ][A-Z]\b|\b[Aa]cceptance(?: criteri|-\d)|\bcriterion #?\d|\bDoD\b` +
		// A label in brackets, or in front of a comment or a test's name. S3, N1, N2 and
		// N4 are what clouds call their storage and machines, F1 is a key.
		`|\((?:[RTDB]\d{1,2}|S[124-9]|N[35-9]|N1\d)[,)]|\bN(?:[35-9]|1\d)\b|(?://|\*|\(|['"])\s*[RTDBUNAQM]\d{1,2}: `)
	// labelWords are in every plan label that has no digit: the pattern is slow, and
	// most lines have neither.
	labelWords  = []string{"udit ", "eview pass", "Stage ", "Wave ", "Variant ", "RM-", "OQ-", "AC-", "RV-", "NFR-", "GAP", "cceptance ", "DoD"}
	internalDoc = regexp.MustCompile(`_devdoc|_devroad|_scoutdoc|__spec_|docs/guides|docs/legacy|test/integration` +
		`|CONSTRAINTS §|\b(?:plan|spec),? §|\bTODO\.md\b|\b[Rr]oadmap\b|RELEASE\.md|deployment-modes-map|\bdecision\.yaml`)
	maintainerFile = regexp.MustCompile(`CONSTRAINTS\.md|CLAUDE\.md|AGENTS\.md`)
	ownerRule      = regexp.MustCompile(`\(owner, \d{4}-\d{2}-\d{2}\)|\bowner(?:'s)? (?:decision|choice)|\bthe owner (?:decided|asked|wants|chose)`)
	// Whole words only: the hub's chart vorpilot-server is published under that name and
	// documented in the core; it is not the extension's repository.
	extensionName = regexp.MustCompile(`\bVorPilot SE\b|\bvorpilot-se\b|\bwith(?:out)? SE\b`)
	// vorp-*, vorp:* and VORP_* stay: names of Kubernetes objects, browser storage
	// and environment variables.
	// The products are VorPilot Desktop, VorPilot Server CE and VorPilot Server.
	oldName = regexp.MustCompile(`\bVor[Pp]\b|\bVORP\b|\bvorp(?:$|[\s/,;)]|'s|\.(?:\s|$))|\bServer (?:SE|Edition)\b|\bVorPilot CE\b|\bCommunity Edition\b`)
	// britishSpelling reads names in the code too (noLicence). "cancelled" is right in both.
	britishSpelling = regexp.MustCompile(`(?i)licenc(?:e|es|ed|ing)|(?:behavi|col|fav|hon|neighb|flav)our|(?:label|model|tunnel|signal)l(?:ed|ing)(?:[^a-z]|$)` +
		`|(?:normal|initial|serial|synchron|organ|author|recogn|canonical|categor|minim|maxim|optim|summar|custom|parameter|capital|central|local|emphas|material|memo|final|visual|random|neutral|special|general)is(?:e|es|ed|er|ers|ing|ation|ations)(?:[^a-z]|$)` +
		`|artefact|judgement|acknowledgement|enrolment|(?:^|[^a-z])(?:defence|catalogue|airgapped)`)
	cssColour = regexp.MustCompile(`(?i)[\w-]*(?:color|background|border|fill|stroke|shadow|outline|foreground|cursor|selection)[\w-]*['"]?\s*:|srgb|oklch|rgba?\(`)
)

// hasPlanLabel is planLabel behind a cheap look for what every label has.
func hasPlanLabel(line string) bool {
	return (strings.ContainsAny(line, "0123456789") ||
		slices.ContainsFunc(labelWords, func(word string) bool { return strings.Contains(line, word) })) &&
		planLabel.MatchString(line)
}

// britishParts are what every British spelling here has: the pattern is slow, and most
// lines have none of them.
var britishParts = []string{"icenc", "our", "lled", "lling", "ise", "isa", "isi", "rtefact", "dgement", "nrolment", "efence", "atalogue", "irgapped"}

// wailsNames are not ours to spell.
var wailsNames = strings.NewReplacer("options.Maximised", "", "ShowWindowMaximised", "", "BackgroundColour", "")

func isBritish(line string) bool {
	line = wailsNames.Replace(line)
	return slices.ContainsFunc(britishParts, func(part string) bool { return strings.Contains(line, part) }) && britishSpelling.MatchString(line)
}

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
			if hasPlanLabel(line) {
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
			if oldName.MatchString(line) {
				kinds = append(kinds, "an old name")
			}
			// What the changelog says of a version already out stays as it was published.
			if isBritish(line) && rel != "CHANGELOG.md" {
				kinds = append(kinds, "British spelling")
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

// TestLanguageRules_Detect pins the rules themselves: what each must catch and
// what it must leave alone.
func TestLanguageRules_Detect(t *testing.T) {
	issue := func(line string) bool { return issueRef.MatchString(line) || bareIssueNumber(line) }
	for name, rule := range map[string]struct {
		found  func(string) bool
		catch  []string
		ignore []string
	}{
		"issue number": {issue,
			[]string{"scout#12", "issue #7", "issue 123", "(#4)", "Pre-#4 the", "a #5-shape race", "// FIX #4: cache", "since #123 the",
				"BUG-2 fix", "bug #1", "bug 3", "regression: issue-33", "issue §4.4"},
			[]string{"color: #000;", "'#264f78'", "&#039;", "%#v", "page#12", "issue 7 pods", "a debug 1 level", "Chromium bug 12345"}},
		"plan label": {hasPlanLabel,
			[]string{"TASK-1", "RCT-2", "WS3", "OQ-2", "AC-x", "RV-a", "NFR-b", "R-7", "Guard 2", "Trap-1", "Audit P1-1:", "audit finding",
				"re-audit doc", "(review 2, N1)", "review P2", "review pass", "pass-2 review", "Phase 2", "(stage 2)", "Stage B", "Wave C",
				"Variant B", "fixed P3-1", "RM-B", "Decision D3", "pre-S8", "(Week 3)", "PHASE 3.2", "TASK 2.4", "P1/P2 kinds", "P3 niche",
				"APPLY-015", "PATCH-001", "the INV-1 case", "the audit fix", "the audit caught", "(S1)", "(R10)", "(N12)", "the N11 defer",
				"// U6: the update", "it('R18: a list", "the GAP-F stream", "(GAP A)", "acceptance criteria", "the acceptance-4 table",
				"criterion #5", "the DoD"},
			[]string{"the first phase", "Amazon (S3)", "Google (N1)", "Google's N1 machines", "Google's N4 machines", "HTTP/2 (H2)", "(F1) help",
				"F1: help", "a pod under review", "the audit level", "step 2", "SHA-256", "a week 3 times", "a GAP event", "acceptance of a file"}},
		"internal document": {internalDoc.MatchString,
			[]string{"_devdoc/x", "_devroad", "_scoutdoc", "__spec_uni", "docs/guides/x.md", "docs/legacy", "test/integration", "CONSTRAINTS §2",
				"in Roadmap A", "TODO.md", "plan §3", "RELEASE.md", "deployment-modes-map", "(decision.yaml)"},
			[]string{"README.md", "RFC 7230 §3.2", "// TODO: none"}},
		"a maintainers' file": {maintainerFile.MatchString,
			[]string{"CONSTRAINTS.md", "CLAUDE.md", "AGENTS.md"}, []string{"CONTRIBUTING.md"}},
		"the owner as a rule": {ownerRule.MatchString,
			[]string{"(owner, 2026-01-02)", "owner's decision", "the owner decided"},
			[]string{"the file's owner", "owner references"}},
		"the extension's name": {extensionName.MatchString,
			[]string{"VorPilot SE", "vorpilot-se", "with SE: %v", "standalone without SE"}, []string{"vorpilot-server", "VorPilot Server", "with SELinux"}},
		"an old name": {oldName.MatchString,
			[]string{"what VorP shows", "this Vorp-side test", "VORP", "suspended by vorp", "vorp/backend/x.go", "what vorp's list", "set by vorp.",
				"a Server SE hub", "the Server Edition", "VorPilot CE", "the Community Edition"},
			[]string{"VorPilot", "vorp-agent", "vorp.example.test", "vorp:connection-recover", "VORP_APP_VERSION", "VorPilot Server CE", "VorPilot Server", "Edition"}},
		"British spelling": {isBritish,
			[]string{"a licence", "noLicence", "Licences", "the behaviour of", "colours", "a neighbour", "labelled", "tunnelling", "normalised", "Initialise(", "organisation",
				"recognises", "an artefact", "judgement", "enrolment", "in defence of", "airgapped"},
			[]string{"license", "licensing", "behavior", "color", "labeled", "cancelled", "otherwise", "advertised", "compromised", "exercise", "emphasis", "isAirgapped", "air-gapped", "aria-labelledby", "options.Maximised,", "four hours", "organisms"}},
	} {
		for _, line := range rule.catch {
			if !rule.found(line) {
				t.Errorf("%s: %q is not caught", name, line)
			}
		}
		for _, line := range rule.ignore {
			if rule.found(line) {
				t.Errorf("%s: %q is caught", name, line)
			}
		}
	}
}

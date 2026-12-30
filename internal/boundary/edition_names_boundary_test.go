// edition_names_boundary_test.go pins that the open core's frontend knows what
// a deployment offers, not which deployment of an extension it is: the extension's
// edition source states capabilities (extensions/types.ts EditionFacts — known,
// label, portForward, userBlock, oidc), and the names of its deployments and
// what follows from them stay the extension's. The test fails if core code or
// its tests, comments included, name them again.
package boundary

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// removedEditionFiles mapped the extension's deployments to their labels.
var removedEditionFiles = []string{
	"frontend/src/lib/deploymentLabels.ts",
}

// extensionEditionNames are its deployments' names — as identifiers, as
// plans, as an extension's own types and functions, and in prose — the flags
// derived from them, and their license's seats.
// licensingRequired is the frontend's camelCase license flag; Scout's own
// config field LicensingRequired (the core's CE image runs without licensing)
// is left alone — the match is case-sensitive.
var extensionEditionNames = regexp.MustCompile(
	`\b(server-standard|server-pro|server-std|serverLicensed|oidcManaged|hasUserIdentity|AppDeployment|` +
		`ServerDeployment|useServerEdition|serverEditionFacts|licensingRequired|Server Standard|Server Pro|Std|serverStd|Free\s*/\s*Pro|` +
		`[Ss]eats?)\b`)

func TestCore_NamesNoExtensionEditions(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range removedEditionFiles {
		_, err := os.Stat(filepath.Join(root, path))
		switch {
		case err == nil:
			t.Errorf("%s exists in the core — the labels of its deployments are an extension's", path)
		case !errors.Is(err, fs.ErrNotExist):
			t.Errorf("%s: %v", path, err)
		}
	}
	var naming []string
	walkCoreSourcesAndTests(t, func(rel, content string) {
		for _, name := range extensionEditionNames.FindAllString(content, -1) {
			naming = append(naming, rel+": "+name)
		}
	})
	if len(naming) > 0 {
		t.Errorf("core code naming an extension's deployment again: %v — the core reads capabilities (useAppEdition)", naming)
	}
}

// TestExtensionEditionNames_Detects pins the detector: what it must catch and
// what it must leave alone (prose about servers, the core's own words).
func TestExtensionEditionNames_Detects(t *testing.T) {
	for _, text := range []string{
		"deployment === 'server-pro'", "'server-standard': 'Server'", "const { oidcManaged } = useAppEdition()",
		"serverLicensed.value", "v-if=\"hasUserIdentity\"", "import type { AppDeployment }",
		"plan === 'server-std'", "useServerEdition()", "// a Server Standard license", "label: 'Server Pro'",
		"(Std/Pro)", "Std / Pro", "stored per user on Std", "await serverStd()", "no Free/Pro limits", "store.licensingRequired", "the seat guard", "Seats left: 3", "a lost seat",
	} {
		if !extensionEditionNames.MatchString(text) {
			t.Errorf("%q: not caught", text)
		}
	}
	for _, text := range []string{
		"// Use server-provided width if available", "server-ce", "Server CE", "showsUser", "portForwardAvailable",
		"editionLabel", "Server builds never emit this value", "a server-standardized format",
		"cfg.LicensingRequired = false", "seated", "seatbelt",
		"base64.StdEncoding", "SetStdHandle", "os.Stdout", "/Free|Pro|Trial/",
	} {
		if extensionEditionNames.MatchString(text) {
			t.Errorf("%q: caught", text)
		}
	}
}

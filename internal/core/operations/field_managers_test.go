package operations

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A write without a field manager is recorded under the name of the process:
// another one on every installation, and another owner for the next deploy.
func TestEveryWriteNamesItsOwner(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	unnamed := regexp.MustCompile(`metav1\.(Patch|Update|Create|Apply)Options\{(\}|[^}]*\})`)
	seen := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, options := range unnamed.FindAllString(string(source), -1) {
			seen++
			if !strings.Contains(options, "FieldManager:") {
				t.Errorf("%s: %s has no FieldManager", name, options)
			}
		}
	}
	if seen < 10 {
		t.Errorf("found %d writes: the pattern no longer matches them", seen)
	}
}

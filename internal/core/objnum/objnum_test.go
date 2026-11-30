// objnum_test.go pins both shapes of an integer field: int64 from
// informers, float64 from JSON; absence and non-numbers report ok=false.
package objnum

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A guard: the packages that read numbers out of unstructured
// objects — table cells, endpoint enrichment, topology summaries — read them
// through objnum. A float64 assertion or switch case there is the bug again.
func TestNoFloat64NumberReads(t *testing.T) {
	dirs := []string{"../printers/extractors", "../subscription", "../topology/matchers"}
	checked := 0
	for _, dir := range dirs {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("no Go files in %s — run from the objnum package directory", dir)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			checked++
			for _, pattern := range []string{".(float64)", "case float64"} {
				if strings.Contains(string(source), pattern) {
					t.Errorf("%s has %q: informers carry int64 — read numbers with objnum", file, pattern)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("checked no files")
	}
}

func TestInt64(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want int64
		ok   bool
	}{
		{int64(443), 443, true}, {int32(53), 53, true}, {8080, 8080, true},
		{float64(30080), 30080, true}, {2.9, 2, true},
		{"443", 0, false}, {nil, 0, false}, {true, 0, false},
	} {
		got, ok := Int64(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Int64(%#v) = %d, %v; want %d, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestText(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want string
		ok   bool
	}{
		{1.5, "1.5", true}, {int64(4), "4", true}, {float64(10000000), "10000000", true},
		{"4", "", false},
	} {
		got, ok := Text(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Text(%#v) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

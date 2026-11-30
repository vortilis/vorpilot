// reveal_test.go pins SaveTextFile: the text is written byte for byte (a BOM
// and non-ASCII included) into Downloads, a taken name gets a numbered
// suffix, and the page cannot name a directory.
package backend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveTextFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	downloads := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	b := &ScoutBackend{}

	text := string(rune(0xfeff)) + "Name,Status\r\ncafé-1,Running\r\n"
	first := b.SaveTextFile(SaveTextFileRequest{FileName: "pods.csv", Text: text})
	if first.Error != "" || first.Path != filepath.Join(downloads, "pods.csv") {
		t.Fatalf("first save = %+v", first)
	}
	written, err := os.ReadFile(first.Path)
	if err != nil || string(written) != text {
		t.Fatalf("written = %q, %v; want %q", written, err, text)
	}

	second := b.SaveTextFile(SaveTextFileRequest{FileName: "pods.csv", Text: "x"})
	if second.Error != "" || second.Path != filepath.Join(downloads, "pods (1).csv") {
		t.Fatalf("second save = %+v, want the (1) suffix", second)
	}

	escaped := b.SaveTextFile(SaveTextFileRequest{FileName: "../../evil.csv", Text: "x"})
	if escaped.Error != "" || escaped.Path != filepath.Join(downloads, "evil.csv") {
		t.Fatalf("a path in the name = %+v, want it reduced to its base in Downloads", escaped)
	}
	if empty := b.SaveTextFile(SaveTextFileRequest{FileName: "", Text: "x"}); empty.Error == "" {
		t.Fatal("an empty name was accepted")
	}
}

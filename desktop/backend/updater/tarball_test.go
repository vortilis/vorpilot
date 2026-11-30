// tarball_test.go — extraction of the macOS update tarball: the .app bundle is
// found, its files, directories and symlinks land under the destination, an
// AppleDouble sidecar never counts as the bundle, and an entry escaping the
// destination is refused before anything is written.

//go:build darwin

package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type tarEntry struct {
	name, body, link string
	typ              byte
}

// writeTarGz writes the entries as a .tar.gz file and returns its path.
func writeTarGz(t *testing.T, entries []tarEntry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o755, Linkname: e.link}
		if e.typ == tar.TypeReg {
			hdr.Mode, hdr.Size = 0o644, int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "update.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractTarGz_TheBundleAndItsEntries(t *testing.T) {
	src := writeTarGz(t, []tarEntry{
		{name: "._VorPilot.app", typ: tar.TypeReg, body: "appledouble"},
		{name: "VorPilot.app/", typ: tar.TypeDir},
		{name: "VorPilot.app/Contents/MacOS/VorPilot", typ: tar.TypeReg, body: "binary"},
		{name: "VorPilot.app/Contents/Current", typ: tar.TypeSymlink, link: "MacOS"},
	})
	dst := t.TempDir()
	app, err := extractTarGz(src, dst)
	if err != nil {
		t.Fatalf("extractTarGz: %v", err)
	}
	if want := filepath.Join(dst, "VorPilot.app"); app != want {
		t.Fatalf("bundle = %q, want %q", app, want)
	}
	if got, err := os.ReadFile(filepath.Join(app, "Contents", "MacOS", "VorPilot")); err != nil || string(got) != "binary" {
		t.Fatalf("binary = %q, %v", got, err)
	}
	if link, err := os.Readlink(filepath.Join(app, "Contents", "Current")); err != nil || link != "MacOS" {
		t.Fatalf("symlink = %q, %v", link, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "._VorPilot.app")); !os.IsNotExist(err) {
		t.Fatalf("AppleDouble sidecar extracted: %v", err)
	}
}

func TestExtractTarGz_RefusesAPathOutsideTheDestination(t *testing.T) {
	src := writeTarGz(t, []tarEntry{
		{name: "VorPilot.app/", typ: tar.TypeDir},
		{name: "../escaped", typ: tar.TypeReg, body: "x"},
	})
	dst := t.TempDir()
	_, err := extractTarGz(src, dst)
	if err == nil || !strings.Contains(err.Error(), "path traversal") {
		t.Fatalf("err = %v, want a path traversal refusal", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "escaped")); !os.IsNotExist(err) {
		t.Fatalf("an escaping entry was written: %v", err)
	}
}

func TestExtractTarGz_NoBundle(t *testing.T) {
	src := writeTarGz(t, []tarEntry{{name: "README", typ: tar.TypeReg, body: "x"}})
	if _, err := extractTarGz(src, t.TempDir()); err == nil {
		t.Fatal("a tarball without a .app directory was accepted")
	}
}

func TestAppBundleDir(t *testing.T) {
	cases := []struct {
		name  string
		typ   byte
		clean string
		want  string
	}{
		{"a bundle directory", tar.TypeDir, "VorPilot.app", "/d/VorPilot.app"},
		{"a directory inside a bundle", tar.TypeDir, "VorPilot.app/Contents", "/d/VorPilot.app"},
		{"a file named like a bundle", tar.TypeReg, "VorPilot.app", ""},
		{"another directory", tar.TypeDir, "Contents", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := appBundleDir(&tar.Header{Typeflag: c.typ}, c.clean, "/d"); got != c.want {
				t.Fatalf("appBundleDir = %q, want %q", got, c.want)
			}
		})
	}
}

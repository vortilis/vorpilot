// tarball.go — safe .tar.gz extraction for macOS .app bundles.
//
// Used by apply_darwin.go to extract the release tarball into a staging
// directory before atomic bundle rename. stdlib-only (archive/tar +
// compress/gzip). Defends against path traversal — entries with ".."
// segments or absolute paths are rejected.
//
// Not used on Linux (.AppImage is a single file) or Windows (single .exe), so
// built on darwin only.

//go:build darwin

package updater

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// extractTarGz decompresses and extracts `src` into `dstDir`. `dstDir`
// must already exist. Returns the path of the top-level .app bundle if
// one is found (convention: our release tarballs contain exactly one
// vorpilot-darwin-*.app directory at the root).
func extractTarGz(src, dstDir string) (string, error) {
	f, err := os.Open(src)
	if err != nil {
		return "", fmt.Errorf("open tarball: %w", err)
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	var topLevelApp string

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("tar next: %w", err)
		}
		// Reject unsafe paths before touching the filesystem.
		clean := filepath.Clean(hdr.Name)
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
			return "", fmt.Errorf("tarball path traversal rejected: %q", hdr.Name)
		}
		// Skip AppleDouble sidecar entries. macOS BSD tar injects these
		// (named `._<filename>`) to ferry extended attributes across
		// filesystems that don't support xattr natively. `tar -tzf`
		// hides them from listings, but Go's archive/tar sees them as
		// regular file entries — and a sidecar named `._foo.app` also
		// matches the ".app" suffix check below, which is how v0.1.3
		// mistakenly picked a 163-byte AppleDouble file as the bundle
		// root. The release Makefile now sets COPYFILE_DISABLE=1 so
		// new tarballs don't carry these entries in the first place,
		// but defensive skip here keeps older tarballs (and any future
		// human-built archives) from tripping the same wire.
		if strings.HasPrefix(filepath.Base(clean), "._") {
			continue
		}
		target := filepath.Join(dstDir, clean)

		if topLevelApp == "" {
			topLevelApp = appBundleDir(hdr, clean, dstDir)
		}

		if err := extractEntry(hdr, tr, target); err != nil {
			return "", err
		}
	}

	if topLevelApp == "" {
		return "", fmt.Errorf("tarball contains no top-level .app bundle")
	}
	return topLevelApp, nil
}

// appBundleDir is the top-level *.app directory an entry belongs to, or "".
// Only a directory entry counts: an earlier version accepted any entry with a
// `.app` suffix in its top segment, which made the AppleDouble sidecar (a
// regular file) eligible too. A .app bundle is always a directory, so TypeDir
// is the correct gate.
func appBundleDir(hdr *tar.Header, clean, dstDir string) string {
	if hdr.Typeflag != tar.TypeDir {
		return ""
	}
	first := strings.SplitN(clean, string(filepath.Separator), 2)[0]
	if !strings.HasSuffix(first, ".app") {
		return ""
	}
	return filepath.Join(dstDir, first)
}

// extractEntry creates one tarball entry at target, a path already checked to
// stay inside the destination.
func extractEntry(hdr *tar.Header, r io.Reader, target string) error {
	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := os.MkdirAll(target, 0o755); err != nil {
			return fmt.Errorf("mkdir: %w", err)
		}
	case tar.TypeReg:
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("mkdir parent: %w", err)
		}
		return writeEntry(target, os.FileMode(hdr.Mode)&0o777, r, hdr.Size)
	case tar.TypeSymlink:
		// .app bundles don't usually contain symlinks at the top level,
		// but frameworks inside Contents/Frameworks do. Preserve them.
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("mkdir parent: %w", err)
		}
		_ = os.Remove(target) // a previous entry of that name, if any
		if err := os.Symlink(hdr.Linkname, target); err != nil {
			return fmt.Errorf("symlink: %w", err)
		}
	default:
		// Hardlinks, devices, FIFOs, etc. — not expected in .app bundles.
		// Skip silently rather than fail; worst case, the missing entry
		// surfaces at launch and user sees a meaningful macOS error.
	}
	return nil
}

// writeEntry writes one regular file of the tarball. The copy is capped at the
// header's size (a header lying about it cannot make us write more), and a
// failed close fails the extraction: an unwritten file would otherwise ship
// inside the installed update.
func writeEntry(target string, mode os.FileMode, r io.Reader, size int64) error {
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	if _, err := io.CopyN(out, r, size); err != nil && !errors.Is(err, io.EOF) {
		_ = out.Close()
		return fmt.Errorf("write body: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close file: %w", err)
	}
	return nil
}

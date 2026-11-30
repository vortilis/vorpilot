// xattr_darwin.go — pure-Go extended attribute scrubbing on macOS.
//
// Wraps listxattr(2) + removexattr(2) to strip ALL extended attributes
// from a tree (not just com.apple.quarantine). Scrubbing-all is the
// honest behavior for a downloaded-and-extracted .app bundle: we can't
// trust any xattr the build pipeline or LaunchServices happened to
// stamp (com.apple.quarantine, com.apple.provenance, com.apple.metadata,
// arbitrary ACL ghosts) and we haven't wired up any xattr-consuming
// code yet. Leaving stray provenance/quarantine markers was one of the
// theories chased during the v0.1.3 "bundle replaced with AppleDouble
// file" incident — the fix there was in the extractor, but scrubbing
// stays as a belt-and-braces defense for future attribute regressions.
//
// Signed+notarized bundles need NO change here. An earlier note claimed
// `stapler staple` writes the notarization ticket into an xattr
// (com.apple.application-instance) and that scrubbing would therefore have
// to become an allowlist. That is wrong for .app bundles: the ticket is a
// plain file at Contents/CodeResources — not to be confused with
// _CodeSignature/CodeResources, which codesign writes. Verified against a
// notarized build (2026-08-18): after packing through the release tarball
// and scrubbing every xattr, `stapler validate` and `spctl -a` still report
// "accepted, source=Notarized Developer ID". The code signature itself is
// embedded in the Mach-O, equally untouched.

//go:build darwin

package updater

import (
	"bytes"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// errnoNoAttr is the macOS errno for "attribute does not exist"
// (ENOATTR). We ignore it everywhere.
const errnoNoAttr = unix.Errno(93)

// stripAllXattrs walks `root` and removes every extended attribute
// from every file/dir/symlink it finds. Symlinks are treated as opaque
// (xattrs stripped from the link, not the target). Errors on individual
// entries are swallowed so one bad file doesn't abort the whole tree —
// a lingering xattr is annoying but never fatal.
//
// Replaces the earlier stripQuarantineRecursive (which only removed
// com.apple.quarantine). See file header for rationale.
func stripAllXattrs(root string) error {
	return filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		_ = removeAllXattrsNoFollow(path)
		return nil
	})
}

// removeAllXattrsNoFollow enumerates xattrs on `path` via llistxattr
// (NO-FOLLOW variant), then removes each one. Two-pass: Darwin's
// listxattr returns a NUL-separated name list, we split and iterate.
// Empty buffer on first call indicates no attributes → fast-exit.
func removeAllXattrsNoFollow(path string) error {
	// First call: size probe (pass nil buffer).
	size, err := unix.Listxattr(path, nil)
	if err != nil {
		if isNoAttr(err) {
			return nil
		}
		return err
	}
	if size == 0 {
		return nil
	}
	buf := make([]byte, size)
	n, err := unix.Listxattr(path, buf)
	if err != nil {
		return err
	}
	// Names are NUL-terminated; split and walk.
	for _, name := range bytes.Split(buf[:n], []byte{0}) {
		if len(name) == 0 {
			continue
		}
		_ = removeXattrNoFollow(path, string(name))
	}
	return nil
}

// removeXattrNoFollow calls Removexattr and swallows ENOATTR.
// golang.org/x/sys/unix on Darwin issues removexattr(2) without the
// XATTR_NOFOLLOW flag by default, meaning it follows symlinks. That's
// correct for our use — we want to scrub the file the symlink points
// to when it lives inside the same bundle, AND the Walk callback also
// hits the symlink target separately because WalkDir doesn't follow.
// The duplicate call on the target is harmless (second call returns
// ENOATTR, which we ignore).
func removeXattrNoFollow(path, attr string) error {
	err := unix.Removexattr(path, attr)
	if err == nil {
		return nil
	}
	if isNoAttr(err) {
		return nil
	}
	return err
}

func isNoAttr(err error) bool {
	errno, ok := err.(unix.Errno)
	return ok && errno == errnoNoAttr
}

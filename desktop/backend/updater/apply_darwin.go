// apply_darwin.go — full .app bundle atomic replace on macOS.
//
// Rationale: we DON'T replace just the binary inside Contents/MacOS/ because
// doing so invalidates the bundle's code signature (once we ship signed
// builds). Replacing the whole bundle via directory rename is atomic on
// the same filesystem and forward-compatible with signing.
//
// Flow:
//   1. Extract tarball into a sibling staging dir (not the final install
//      location — keeps the old bundle untouched if anything goes wrong)
//   2. Strip com.apple.quarantine xattr from the entire extracted tree
//   3. Rename current bundle → .old
//   4. Rename extracted bundle → current
//   5. Remove .old on success (async, best-effort)
//
// Rollback: if step 4 fails, step 3 is reversed to restore the old bundle.
//
// TODO(signing): when we migrate to signed builds:
//   - Run `codesign -v --verify --strict --deep <new>` before rename.
//     Verifies the bundle's signature matches Apple's requirements and
//     the notarization ticket is present+valid. Abort update on failure.
//   - Consider dropping the .old retention window (signed builds have a
//     stronger rollback story via Time Machine; unsigned builds need the
//     manual .old fallback we keep below).

//go:build darwin

package updater

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// currentBundlePath returns the absolute path of the running .app bundle,
// derived from os.Executable(). For a bundle at /Applications/VorPilot.app,
// os.Executable returns /Applications/VorPilot.app/Contents/MacOS/vorpilot,
// so we walk two directories up.
//
// Returns ErrBundleNotFound when the binary isn't inside a .app structure
// (e.g. running via `go run` during development — auto-update can't apply).
func currentBundlePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("os.Executable: %w", err)
	}
	// Resolve symlinks so relative-parent math is stable.
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("eval symlinks: %w", err)
	}
	// Expect: .../X.app/Contents/MacOS/vorpilot
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if filepath.Ext(bundle) != ".app" {
		return "", ErrBundleNotFound
	}
	return bundle, nil
}

// applyPlatform extracts the downloaded tarball and atomically swaps it
// into place. Caller guarantees `tarballPath` has passed SHA256 verify.
func applyPlatform(_ context.Context, tarballPath string) error {
	currentBundle, err := currentBundlePath()
	if err != nil {
		return err
	}

	parent := filepath.Dir(currentBundle)
	// Extract into a sibling dir so the rename in step 4 is same-filesystem
	// (atomic). /tmp may be a different volume, which would demote rename
	// to copy+delete.
	stage, err := os.MkdirTemp(parent, ".vorpilot-update-*")
	if err != nil {
		return fmt.Errorf("mkdtemp: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }() // cleanup on all paths (rename moves the dir out)

	extractedApp, err := extractTarGz(tarballPath, stage)
	if err != nil {
		return fmt.Errorf("extract: %w", err)
	}

	// Scrub every extended attribute from the extracted bundle before
	// moving it into place. Covers com.apple.quarantine (the Sequoia
	// "damaged app" trigger on unsigned bundles) and com.apple.provenance
	// (harmless but noisy — leaving it encouraged LaunchServices to race
	// with our rename in v0.1.3's incident, even though the root cause
	// was the extractor's AppleDouble sidecar confusion).
	// See xattr_darwin.go for the TODO(signing) caveat.
	if err := stripAllXattrs(extractedApp); err != nil {
		return fmt.Errorf("strip xattrs: %w", err)
	}

	oldBackup := currentBundle + ".old"
	_ = os.RemoveAll(oldBackup) // previous failed update left residue — clean

	if err := os.Rename(currentBundle, oldBackup); err != nil {
		return fmt.Errorf("backup current bundle: %w", err)
	}
	if err := os.Rename(extractedApp, currentBundle); err != nil {
		// Restore — put the old bundle back so user isn't stranded.
		_ = os.Rename(oldBackup, currentBundle)
		return fmt.Errorf("install new bundle: %w", err)
	}

	// Best-effort cleanup of the backup. If removal fails, it's left for
	// the user (or the next update cycle's RemoveAll above). Not fatal.
	go func() { _ = os.RemoveAll(oldBackup) }()

	return nil
}

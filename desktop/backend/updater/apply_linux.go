// apply_linux.go — .AppImage atomic replace on Linux.
//
// AppImages are self-contained single files; replacement is a plain
// os.Rename on the same filesystem. No quarantine, no Gatekeeper, no
// tarball — the release asset IS the executable.
//
// Note: the `linux/amd64` build target in /Makefile is currently a TODO
// (Docker cross-compile). This file is the companion that will wire up
// once we ship a Linux release asset. It compiles now so the updater
// package builds on linux.
//
// TODO(signing): Linux has no centralized "notarization" equivalent, but
// shipping detached PGP or minisign signatures alongside the AppImage is
// a common convention. We'll verify in verify-file-fetch rather than here
// — this file stays the same whether signed or not.

//go:build linux

package updater

import (
	"context"
	"fmt"
	"log"
	"os"
)

func currentBundlePath() (string, error) {
	// AppImage runtime (type2, the format linuxdeploy produces) exports
	// $APPIMAGE with the absolute on-disk path of the .AppImage file
	// before exec'ing AppRun inside the FUSE mount. os.Executable()
	// resolves to that read-only mount (typically
	// /tmp/.mount_vorpilXXXX/AppRun) — renaming there fails with EROFS.
	// Prefer $APPIMAGE when present; fall back to os.Executable() for
	// non-AppImage Linux builds (e.g. future .deb/.rpm or raw binaries).
	//
	// Spec: https://docs.appimage.org/packaging-guide/environment-variables.html
	if appimage := os.Getenv("APPIMAGE"); appimage != "" {
		log.Printf("updater: currentBundlePath via $APPIMAGE = %s", appimage)
		return appimage, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("os.Executable: %w", err)
	}
	log.Printf("updater: currentBundlePath via os.Executable = %s", exe)
	// .AppImage: executable IS the artifact. No bundle structure.
	return exe, nil
}

// applyPlatform swaps the current .AppImage with the freshly downloaded
// one. `tarballPath` is a misnomer on Linux — the release asset is the
// .AppImage itself, not a compressed archive — but the updater.go flow
// passes whatever it downloaded to this function unchanged.
func applyPlatform(_ context.Context, newImage string) error {
	current, err := currentBundlePath()
	if err != nil {
		log.Printf("updater/linux: currentBundlePath failed: %v", err)
		return err
	}
	log.Printf("updater/linux: apply swap current=%s new=%s", current, newImage)

	// Make the downloaded file executable before swap.
	if err := os.Chmod(newImage, 0o755); err != nil {
		log.Printf("updater/linux: chmod %s failed: %v", newImage, err)
		return fmt.Errorf("chmod: %w", err)
	}

	backup := current + ".old"
	_ = os.Remove(backup)

	if err := os.Rename(current, backup); err != nil {
		log.Printf("updater/linux: rename current -> .old failed: %v", err)
		return fmt.Errorf("backup current: %w", err)
	}
	if err := os.Rename(newImage, current); err != nil {
		log.Printf("updater/linux: rename new -> current failed: %v (rolling back)", err)
		_ = os.Rename(backup, current)
		return fmt.Errorf("install new: %w", err)
	}
	log.Printf("updater/linux: swap complete, background-removing %s", backup)
	go func() { _ = os.Remove(backup) }()
	return nil
}

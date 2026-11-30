// apply_windows.go — .exe swap on Windows.
//
// Windows holds an exclusive handle on a running executable, so you can't
// os.WriteFile over it. The trick is:
//   1. Rename the running .exe to .old (Windows allows renaming an open
//      file, just not writing to it).
//   2. Write the new .exe at the original path.
//   3. Best-effort cleanup of .old: schedule deletion on next reboot via
//      MoveFileEx(MOVEFILE_DELAY_UNTIL_REBOOT), and hide it so the user
//      doesn't see stray .old files in Program Files.
//
// We also strip the Zone.Identifier alternate data stream from the new
// .exe — that's the NTFS marker LaunchServices-equivalent puts on any
// file downloaded from the internet. Without stripping, SmartScreen
// treats the file as "downloaded" on each launch and shows "Windows
// protected your PC" on first run. With it stripped, the user still
// sees SmartScreen the first time (until reputation builds up) but not
// as aggressively.
//
// Stripping the ADS does NOT invalidate the Authenticode signature, despite
// Microsoft's "do not modify signed files" guidance: Zone.Identifier is a
// separate NTFS stream, not part of the PE image the signature covers. Do not
// "fix" this by leaving it in place.
//
// Signing: the .exe is Authenticode-signed at build time with an
// SSL.com IV certificate through their cloud eSigner. That is what lets Smart
// App Control admit the binary — SAC checks every executable, not only
// downloaded ones — and it sharply reduces Defender false positives on our
// garbled output. It does NOT buy instant SmartScreen trust: file-hash
// reputation never accrues for us, because every release is a new binary, so
// the only reputation we accumulate is the certificate's, across releases.
// (EV would not help either — Microsoft dropped EV's automatic reputation.)
// Nothing in this file changes; the cost is paid externally, at build time.

//go:build windows

package updater

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

func currentBundlePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("os.Executable: %w", err)
	}
	return exe, nil
}

// applyPlatform swaps the running .exe with the downloaded one.
func applyPlatform(_ context.Context, newExe string) error {
	current, err := currentBundlePath()
	if err != nil {
		return err
	}

	old := current + ".old"
	// Clean residue from a previous failed update. If .old is still in use
	// (e.g. user never rebooted since last update), Remove fails harmlessly.
	_ = os.Remove(old)

	if err := os.Rename(current, old); err != nil {
		return fmt.Errorf("rename current to .old: %w", err)
	}
	if err := os.Rename(newExe, current); err != nil {
		_ = os.Rename(old, current) // rollback
		return fmt.Errorf("install new exe: %w", err)
	}

	_ = stripZoneIdentifier(current)
	_ = hideFile(old)
	_ = scheduleDeleteOnReboot(old)

	return nil
}

// stripZoneIdentifier removes the NTFS alternate data stream that Windows
// uses to mark files as "came from the internet". It's a plain file-like
// stream named `:Zone.Identifier` — deleting is a DeleteFile on the ADS
// path. Safe to call unconditionally; not-present is not an error.
func stripZoneIdentifier(path string) error {
	adsPath, err := syscall.UTF16PtrFromString(path + ":Zone.Identifier")
	if err != nil {
		return err
	}
	// DeleteFileW returns 0 on failure; we ignore the specific error since
	// "file not found" is the normal case when no MOTW marker was set.
	if r, _, err := syscall.NewLazyDLL("kernel32.dll").
		NewProc("DeleteFileW").Call(uintptr(unsafe.Pointer(adsPath))); r == 0 {
		return err
	}
	return nil
}

// hideFile sets FILE_ATTRIBUTE_HIDDEN on the .old backup so the user
// doesn't see it in normal Explorer views.
func hideFile(path string) error {
	const FILE_ATTRIBUTE_HIDDEN = 0x02
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return syscall.SetFileAttributes(p, FILE_ATTRIBUTE_HIDDEN)
}

// scheduleDeleteOnReboot flags `path` for removal by the Windows session
// manager at next boot. This is the supported way to delete a file that's
// still in use. For our case the running process is the .old's file, so
// it's guaranteed held open until exit.
func scheduleDeleteOnReboot(path string) error {
	const MOVEFILE_DELAY_UNTIL_REBOOT = 0x04
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	r, _, err := syscall.NewLazyDLL("kernel32.dll").
		NewProc("MoveFileExW").Call(
		uintptr(unsafe.Pointer(p)),
		0, // lpNewFileName = NULL → delete
		uintptr(MOVEFILE_DELAY_UNTIL_REBOOT),
	)
	if r == 0 {
		return err
	}
	return nil
}

//go:build windows

// engine_subprocess_windows_test.go — verifies the Windows engine launch seam.
// engineConfigureSubprocess must install BOTH halves:
// the ctx-kill plumbing (Cancel + WaitDelay — the fork's cmd.Run() path needs
// a fully configured command) AND CREATE_NO_WINDOW, so
// a GUI-subsystem parent never spawns a visible console window per plugin launch.
//
// The missing Windows twin of engine_subprocess_unix_test.go is what let the
// console-window gap ship unnoticed. Note the honest limit: with no Windows
// runner these asserts are a compile-time contract type-checked by
// `GOOS=windows go vet`, not an executed regression guard — the same status
// exec_reaper_windows_test.go carries.
package execauth

import (
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestEngineConfigureSubprocess_HidesConsoleAndInstallsKillPlumbing(t *testing.T) {
	// Never started — we only inspect the configured *exec.Cmd.
	cmd := exec.Command("cmd.exe", "/c", "exit")
	const grace = 3 * time.Second

	engineConfigureSubprocess(cmd, grace)

	if cmd.SysProcAttr == nil {
		t.Fatalf("Windows variant must set SysProcAttr (console-window suppression)")
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("CreationFlags = %#x, want CREATE_NO_WINDOW (%#x) set — a GUI-subsystem "+
			"parent would otherwise open a console window per plugin launch",
			cmd.SysProcAttr.CreationFlags, uint32(windows.CREATE_NO_WINDOW))
	}
	// HideWindow (SW_HIDE) must stay OFF: it buys nothing over CREATE_NO_WINDOW for a
	// console plugin and would hide a GUI plugin's own sign-in window.
	if cmd.SysProcAttr.HideWindow {
		t.Fatalf("HideWindow must stay false — it would hide a GUI plugin's own sign-in window")
	}

	// Kill plumbing must survive the SysProcAttr addition.
	if cmd.Cancel == nil {
		t.Fatalf("engineConfigureSubprocess must install cmd.Cancel (ctx-kill hook)")
	}
	if cmd.WaitDelay != grace {
		t.Fatalf("cmd.WaitDelay = %v, want %v", cmd.WaitDelay, grace)
	}
	// Cancel on a not-yet-started cmd is a no-op (Process == nil) and must not panic.
	if err := cmd.Cancel(); err != nil {
		t.Fatalf("Cancel on a non-started cmd should be a no-op, got %v", err)
	}
}

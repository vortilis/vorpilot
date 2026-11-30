//go:build !windows

// engine_subprocess_unix_test.go — verifies the Unix engine kill seam.
// engineConfigureSubprocess must install the same self-contained
// plumbing as configureSubprocess (Setpgid + Cancel + WaitDelay) so the fork's
// cmd.Run() path gets process-tree cancellation.
package execauth

import (
	"os/exec"
	"testing"
	"time"
)

func TestEngineConfigureSubprocess_InstallsCancelAndWaitDelay(t *testing.T) {
	cmd := exec.Command("true")
	const grace = 3 * time.Second

	engineConfigureSubprocess(cmd, grace)

	if cmd.Cancel == nil {
		t.Fatalf("engineConfigureSubprocess must install cmd.Cancel (ctx-kill hook)")
	}
	if cmd.WaitDelay != grace {
		t.Fatalf("cmd.WaitDelay = %v, want %v", cmd.WaitDelay, grace)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Fatalf("Unix variant must set SysProcAttr.Setpgid (process-group kill)")
	}
	// Cancel on a not-yet-started cmd is a no-op (Process == nil) and must not
	// panic — mirrors configureSubprocess's nil guard.
	if err := cmd.Cancel(); err != nil {
		t.Fatalf("Cancel on a non-started cmd should be a no-op, got %v", err)
	}
}

//go:build windows

// engine_subprocess_windows.go — Windows kill plumbing for an engine-owned
// exec.Cmd.
//
// The execfork engine's newCmd closure hands the *exec.Cmd to the fork, which
// runs cmd.Run() directly. A Windows Job Object requires a post-Start assignment
// hook that this path cannot provide; trying to stage a handle before cmd.Run
// would leak it and leave cancellation targeting an empty job.
//
// So this helper installs ONLY a single-process Cancel + WaitDelay — no
// Job-Object staging machinery, hence no leak. The lone plugin process
// is still terminated on ctx cancel (exec.CommandContext default + this
// Cancel). Grandchild process-tree kill on Windows (Job-Object done right) is
// NOT solved here: a plugin that forks helpers may leave those helpers running
// until the OS-reaper's age-threshold sweep collects them. That is a
// known limitation, not a regression (a handle/map leak — the real hazard — is
// exactly what this file avoids).
//
// ── Console window ───────────────────────────────────────────────────
// The launch ALSO sets SysProcAttr.CreationFlags = CREATE_NO_WINDOW. VorPilot is
// a GUI-subsystem (Wails) process with no console of its own, so Windows hands
// every console child a FRESH console window — one per plugin launch (~20 at
// startup on a kubeconfig with 20 expired exec clusters, each stealing the
// foreground until it closes, so the app window cannot come up). CREATE_NO_WINDOW
// gives the child a console that is never displayed; the plugin's own helpers
// inherit it, as does the cmd.exe Windows spawns implicitly for .cmd/.bat shims
// (az.cmd, gcloud.cmd).
//
// Known limitation: in a CONSOLE-attached build (a dev run of a non-GUI binary
// built from these packages) an interactive plugin that reaches for CONIN$ /
// AttachConsole lands on the invisible console. That scenario is outside the
// supported desktop-only scope.
package execauth

import (
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// engineConfigureSubprocess installs the Windows launch plumbing for an
// engine-owned exec.Cmd: CREATE_NO_WINDOW (no console window) plus a
// single-process Cancel + WaitDelay.
func engineConfigureSubprocess(cmd *exec.Cmd, killGrace time.Duration) {
	// No console window for the child. HideWindow (SW_HIDE) is deliberately
	// NOT set — it adds nothing over CREATE_NO_WINDOW for a console plugin, and
	// for a GUI-subsystem plugin binary it would hide the plugin's OWN sign-in
	// window, exactly what must be kept ("a browser on an explicit
	// user click is wanted").
	//
	// Hiding costs nothing: the fork wires cmd.Stdin ONLY when interactive
	// (execfork/exec.go), and isInteractive requires
	// os.Stdin to be a terminal — never true in the shipped windowsgui build; an
	// interactiveMode: Always config fails with "standard input is not a terminal"
	// BEFORE the process is created. stdout is always a buffer,
	// stderr always os.Stderr, and Go always passes std handles via
	// STARTF_USESTDHANDLES — so the window was already blank and deaf.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	cmd.WaitDelay = killGrace
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}

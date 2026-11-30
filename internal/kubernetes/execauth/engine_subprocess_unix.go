//go:build !windows

// engine_subprocess_unix.go — Unix (!windows) kill plumbing for an
// engine-owned exec.Cmd.
//
// The execfork engine's newCmd closure hands the *exec.Cmd to the FORK, which
// runs cmd.Run() (= Start()+Wait()). On Unix configureSubprocess is
// self-contained (it only sets
// SysProcAttr.Setpgid + cmd.Cancel SIGKILL -pgid + cmd.WaitDelay — no
// post-start state to clean up), so the engine delegates straight to it.
package execauth

import (
	"os/exec"
	"time"
)

// engineConfigureSubprocess installs the Unix kill plumbing for an engine-owned
// exec.Cmd. Identical to configureSubprocess (Setpgid + Cancel SIGKILL -pgid +
// WaitDelay) — no Job-Object state, so it composes with the fork's cmd.Run()
// path.
func engineConfigureSubprocess(cmd *exec.Cmd, killGrace time.Duration) {
	configureSubprocess(cmd, killGrace) // self-contained on Unix
}

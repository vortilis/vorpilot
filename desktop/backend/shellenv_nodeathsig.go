//go:build !windows && !linux

// shellenv_nodeathsig.go — macOS has no signal for a child when its parent
// dies. A quit or Restart ends the read's shells (StopShellEnv); a crash
// cannot: if the app crashes while a startup file hangs, the shell it was
// reading (shellenv_unix.go) lives on until that file ends. Known limit.
package backend

import "syscall"

func setParentDeathSignal(*syscall.SysProcAttr) {}

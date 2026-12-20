// shellenv_linux.go — the shell the start reads (shellenv_unix.go) is killed
// if the app dies while it waits. Only the shell itself: what its startup
// files started lives on, as on macOS (shellenv_nodeathsig.go). The signal
// follows the OS thread that started the shell, which the Go runtime keeps.
package backend

import "syscall"

func setParentDeathSignal(attr *syscall.SysProcAttr) {
	attr.Pdeathsig = syscall.SIGKILL
}

//go:build unix

// exec_reaper_unix.go — shared POSIX process-group tree-kill for the
// OS-reaper. The per-OS env-marker ENUMERATION lives in the OS-specific siblings
// (exec_reaper_linux.go reads /proc; exec_reaper_darwin.go reads KERN_PROCARGS2),
// because reading another process's environment differs sharply between Linux and
// macOS. The tree-kill itself is identical POSIX on both: the marked plugin was
// launched Setpgid=true, so its pid IS the pgid and Kill(-pgid, SIGKILL) reaps the
// plugin + its non-detached grandchildren (gcloud/tsh helpers) but NOT a browser
// the plugin detached into a new session (N4 boundary). Mirrors the engine's own
// subprocess_unix.go primitive.
package execauth

import "syscall"

// killProcessTree SIGKILLs the process GROUP rooted at pid. Negative pid = process
// group; pid == pgid because the plugin was launched Setpgid=true. A pid that
// already exited yields ESRCH → treated as already-gone (nil), race-tolerant.
func killProcessTree(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

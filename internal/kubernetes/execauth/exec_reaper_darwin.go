//go:build darwin

// exec_reaper_darwin.go — macOS env-marker enumeration for the OS-reaper.
// macOS has no /proc and `ps -E` does not surface another process's environment on
// modern releases, so this reads each process's args+env block via
// sysctl(KERN_PROCARGS2) and matches SCOUT_EXEC_REAPER_MARKER. Start time comes
// from the kinfo_proc (KERN_PROC_PID → P_starttime). Same-uid processes only
// (KERN_PROCARGS2 is permitted for them); a denied/vanished pid is skipped
// (read-only, race-tolerant). The process-group tree-kill is the shared POSIX
// primitive in exec_reaper_unix.go.
package execauth

import (
	"bytes"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// kernProcArgs2 is the KERN_PROCARGS2 sub-OID (stable macOS value); not exported as
// a named constant by x/sys/unix, so it is named here.
const kernProcArgs2 = 49

// enumerateMarkedDescendants lists all same-uid processes, reads each one's
// args+env via KERN_PROCARGS2, and returns those whose env carries
// SCOUT_EXEC_REAPER_MARKER == marker with their start time.
func enumerateMarkedDescendants(marker string) []markedProc {
	if marker == "" {
		return nil
	}
	pids, err := listPIDs()
	if err != nil {
		return nil
	}
	needle := []byte(reaperMarkerKey + "=" + marker)
	var out []markedProc
	for _, pid := range pids {
		if pid <= 0 {
			continue
		}
		if !procArgsContain(pid, needle) {
			continue
		}
		out = append(out, markedProc{pid: pid, started: procStartTime(pid)})
	}
	return out
}

// listPIDs returns all pids via sysctl(KERN_PROC_ALL) → []kinfo_proc, reading the
// pid field by offset (Proc.P_pid). Uses the typed helper where possible.
func listPIDs() ([]int, error) {
	raw, err := unix.SysctlRaw("kern.proc.all")
	if err != nil {
		return nil, err
	}
	const kinfoProcSize = int(unsafe.Sizeof(unix.KinfoProc{}))
	if kinfoProcSize == 0 {
		return nil, nil
	}
	n := len(raw) / kinfoProcSize
	pids := make([]int, 0, n)
	for i := 0; i < n; i++ {
		kp := (*unix.KinfoProc)(unsafe.Pointer(&raw[i*kinfoProcSize]))
		pids = append(pids, int(kp.Proc.P_pid))
	}
	return pids, nil
}

// procArgsContain reads pid's KERN_PROCARGS2 block and reports whether it contains
// needle (a NAME=value env entry). The block layout is: int32 argc, then the exec
// path, then argc NUL-terminated argv strings, then NUL-terminated env strings —
// a substring match over the whole block is sufficient for a marker probe.
func procArgsContain(pid int, needle []byte) bool {
	mib := []int32{unix.CTL_KERN, kernProcArgs2, int32(pid)}
	var size uintptr
	// First call: query the required size.
	if err := sysctlMIB(mib, nil, &size); err != nil || size == 0 {
		return false
	}
	buf := make([]byte, size)
	if err := sysctlMIB(mib, &buf[0], &size); err != nil {
		return false
	}
	if size < 4 {
		return false
	}
	return bytes.Contains(buf[:size], needle)
}

// procStartTime returns pid's start time from kinfo_proc.P_starttime, or now() if
// it cannot be read (so a readable-but-timeless process is treated as young).
func procStartTime(pid int) time.Time {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil {
		return time.Now()
	}
	tv := kp.Proc.P_starttime
	return time.Unix(int64(tv.Sec), int64(tv.Usec)*1000)
}

// sysctlMIB performs a raw sysctl over a numeric MIB (needed for KERN_PROCARGS2,
// which has no registered name). old==nil queries the size into *oldlen.
func sysctlMIB(mib []int32, old *byte, oldlen *uintptr) error {
	var oldp unsafe.Pointer
	if old != nil {
		oldp = unsafe.Pointer(old)
	}
	// SYS_SYSCTL is the only way to issue a NUMERIC-MIB sysctl: x/sys/unix exposes
	// only name-based SysctlRaw, and KERN_PROCARGS2 has no registered name. The
	// libSystem wrapper staticcheck suggests does not cover this MIB.
	sysctlTrap := uintptr(unix.SYS_SYSCTL) //nolint:staticcheck // numeric-MIB sysctl (KERN_PROCARGS2) has no named wrapper
	_, _, errno := unix.Syscall6(
		sysctlTrap,
		uintptr(unsafe.Pointer(&mib[0])),
		uintptr(len(mib)),
		uintptr(oldp),
		uintptr(unsafe.Pointer(oldlen)),
		0, 0,
	)
	if errno != 0 {
		return errno
	}
	return nil
}

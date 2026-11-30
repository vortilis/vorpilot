//go:build windows

// exec_reaper_windows.go — Windows descendant enumeration + ppid-tree kill for the
// OS-reaper. Enumeration: a CreateToolhelp32Snapshot walk lists (pid, ppid,
// start-time); each candidate's environment block is read out-of-process (PEB →
// ProcessParameters.Environment via ReadProcessMemory) and matched against the
// durable marker SCOUT_EXEC_REAPER_MARKER. Tree-kill: walk the ppid tree rooted at
// the marked plugin pid (children-first) and OpenProcess(PROCESS_TERMINATE) +
// TerminateProcess each.
//
// OUT-OF-BAND: it does not create or reuse an engine Job Object.
// This is the first real Windows descendant-kill in Scout — it covers the
// reaper half only; the engine path (single-process kill) stays open.
//
// Ships day 1. Behavioural verification is
// best-effort on a Windows runner; the GOOS=windows cross-compile gate is the
// mandatory day-1 enforcement.
package execauth

import (
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// enumerateMarkedDescendants snapshots the process table, reads each process's
// environment, and returns those carrying SCOUT_EXEC_REAPER_MARKER == marker with
// their start time. Read-only + race-tolerant: a process that vanishes or denies
// access mid-scan is skipped.
func enumerateMarkedDescendants(marker string) []markedProc {
	if marker == "" {
		return nil
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	needle := reaperMarkerKey + "=" + marker
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil
	}
	var out []markedProc
	for {
		pid := entry.ProcessID
		if pid != 0 && processEnvContains(pid, needle) {
			out = append(out, markedProc{pid: int(pid), started: processStartTime(pid)})
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break // ERROR_NO_MORE_FILES → end of snapshot
		}
	}
	return out
}

// processStartTime returns the process creation time, or now() if it cannot be
// read (so a readable-but-timeless process is treated as young and spared).
func processStartTime(pid uint32) time.Time {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return time.Now()
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return time.Now()
	}
	return time.Unix(0, creation.Nanoseconds())
}

// processEnvContains reads pid's environment block out-of-process (PEB →
// ProcessParameters.Environment) and reports whether it contains needle. Any
// access failure → false (skip; race/permission tolerant).
func processEnvContains(pid uint32, needle string) bool {
	h, err := windows.OpenProcess(
		windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()

	var pbi windows.PROCESS_BASIC_INFORMATION
	var retLen uint32
	if err := windows.NtQueryInformationProcess(
		h, windows.ProcessBasicInformation,
		unsafe.Pointer(&pbi), uint32(unsafe.Sizeof(pbi)), &retLen); err != nil {
		return false
	}
	if pbi.PebBaseAddress == nil {
		return false
	}

	// Read PEB → ProcessParameters pointer → RTL_USER_PROCESS_PARAMETERS →
	// Environment pointer + size, then the environment block itself.
	var peb windows.PEB
	if !readStruct(h, uintptr(unsafe.Pointer(pbi.PebBaseAddress)), unsafe.Pointer(&peb), unsafe.Sizeof(peb)) {
		return false
	}
	if peb.ProcessParameters == nil {
		return false
	}
	var params windows.RTL_USER_PROCESS_PARAMETERS
	if !readStruct(h, uintptr(unsafe.Pointer(peb.ProcessParameters)), unsafe.Pointer(&params), unsafe.Sizeof(params)) {
		return false
	}
	if params.Environment == nil || params.EnvironmentSize == 0 {
		return false
	}
	size := params.EnvironmentSize
	if size > 1<<20 { // cap at 1 MiB — defensive against a corrupt size
		size = 1 << 20
	}
	buf := make([]uint16, size/2)
	var read uintptr
	if err := windows.ReadProcessMemory(
		h, uintptr(params.Environment),
		(*byte)(unsafe.Pointer(&buf[0])), size, &read); err != nil {
		return false
	}
	return strings.Contains(decodeEnvBlock(buf), needle)
}

// readStruct reads sizeBytes from the remote process at addr into dst. Returns
// false on any short/failed read.
func readStruct(h windows.Handle, addr uintptr, dst unsafe.Pointer, sizeBytes uintptr) bool {
	var read uintptr
	err := windows.ReadProcessMemory(h, addr, (*byte)(dst), sizeBytes, &read)
	return err == nil && read == sizeBytes
}

// decodeEnvBlock turns a UTF-16 NUL-separated environment block into a single
// newline-joined string so a substring marker match is straightforward.
func decodeEnvBlock(buf []uint16) string {
	var sb strings.Builder
	start := 0
	for i, c := range buf {
		if c == 0 {
			if i > start {
				sb.WriteString(windows.UTF16ToString(buf[start:i]))
				sb.WriteByte('\n')
			}
			start = i + 1
		}
	}
	return sb.String()
}

// killProcessTree walks the ppid tree rooted at pid (children-first) and
// TerminateProcess each member — the out-of-band equivalent of the Unix
// process-group kill, reaching grandchildren WITHOUT a Job Object (no pendingJobs
// handle leak). A pid that already exited is skipped.
func killProcessTree(pid int) error {
	children := buildChildMap()
	var order []uint32
	collectSubtree(uint32(pid), children, &order, map[uint32]bool{})
	// Children-first so a parent cannot re-parent/respawn before its kids die.
	for i := len(order) - 1; i >= 0; i-- {
		terminate(order[i])
	}
	return nil
}

// buildChildMap snapshots the process table into a pid→children adjacency map.
func buildChildMap() map[uint32][]uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil
	}
	m := map[uint32][]uint32{}
	for {
		m[entry.ParentProcessID] = append(m[entry.ParentProcessID], entry.ProcessID)
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return m
}

// collectSubtree appends pid and all its descendants (DFS) to out. visited bounds
// the recursion: a Windows ppid is a stale snapshot field, so PID reuse can in
// principle form a cycle in the adjacency map (A→B→A); without a visited guard a
// cycle would recurse until the stack overflows and crashes the whole Scout
// process. Each pid is collected at most once (the kill is idempotent anyway).
func collectSubtree(pid uint32, children map[uint32][]uint32, out *[]uint32, visited map[uint32]bool) {
	if visited[pid] {
		return // already walked — guards against a ppid cycle / self-parent (PID reuse)
	}
	visited[pid] = true
	*out = append(*out, pid)
	for _, c := range children[pid] {
		collectSubtree(c, children, out, visited)
	}
}

// terminate OpenProcess(PROCESS_TERMINATE) + TerminateProcess; best-effort
// (already-gone / access-denied is ignored).
func terminate(pid uint32) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(h) }()
	_ = windows.TerminateProcess(h, 1)
}

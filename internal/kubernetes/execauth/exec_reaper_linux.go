//go:build linux

// exec_reaper_linux.go — Linux env-marker enumeration for the OS-reaper.
// Scans /proc/<pid>/environ for SCOUT_EXEC_REAPER_MARKER and derives each match's
// start time from /proc/<pid>/stat field 22 (starttime in clock ticks since boot)
// + /proc/stat btime. Read-only + race-tolerant: a pid that vanishes mid-scan is
// skipped. The process-group tree-kill is the shared POSIX primitive in
// exec_reaper_unix.go.
package execauth

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// enumerateMarkedDescendants returns every live process whose environment carries
// SCOUT_EXEC_REAPER_MARKER == marker, with its start time.
func enumerateMarkedDescendants(marker string) []markedProc {
	if marker == "" {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	needle := reaperMarkerKey + "=" + marker
	bootTime, haveBoot := linuxBootTime()
	var out []markedProc
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, perr := strconv.Atoi(e.Name())
		if perr != nil {
			continue // not a pid dir
		}
		environ, rerr := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		if rerr != nil {
			continue // gone / not readable — skip
		}
		if !environContains(environ, needle) {
			continue
		}
		started := time.Now()
		if haveBoot {
			if st, ok := linuxProcStart(e.Name(), bootTime); ok {
				started = st
			}
		}
		out = append(out, markedProc{pid: pid, started: started})
	}
	return out
}

// environContains reports whether the NUL-separated environ blob contains needle
// as a whole NAME=value entry.
func environContains(environ []byte, needle string) bool {
	for _, kv := range strings.Split(string(environ), "\x00") {
		if kv == needle {
			return true
		}
	}
	return false
}

// linuxBootTime reads the kernel boot epoch from /proc/stat (btime line).
func linuxBootTime() (time.Time, bool) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "btime ") {
			secs, perr := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64)
			if perr != nil {
				return time.Time{}, false
			}
			return time.Unix(secs, 0), true
		}
	}
	return time.Time{}, false
}

// linuxProcStart converts /proc/<pid>/stat field 22 (starttime, clock ticks since
// boot) to a wall-clock start time. Field 2 (comm) may contain spaces/parens, so
// parsing starts after the final ')'.
func linuxProcStart(pidDir string, bootTime time.Time) (time.Time, bool) {
	data, err := os.ReadFile(filepath.Join("/proc", pidDir, "stat"))
	if err != nil {
		return time.Time{}, false
	}
	s := string(data)
	rp := strings.LastIndex(s, ")")
	if rp < 0 || rp+1 >= len(s) {
		return time.Time{}, false
	}
	fields := strings.Fields(s[rp+1:])
	// After ')' the next field is state (field 3); starttime is field 22 → index 19.
	const starttimeIdx = 19
	if len(fields) <= starttimeIdx {
		return time.Time{}, false
	}
	ticks, perr := strconv.ParseInt(fields[starttimeIdx], 10, 64)
	if perr != nil {
		return time.Time{}, false
	}
	const hz = int64(100) // USER_HZ (CLK_TCK) is 100 on Scout-targeted Linux kernels
	secs := ticks / hz
	nsec := (ticks % hz) * (int64(time.Second) / hz)
	return bootTime.Add(time.Duration(secs)*time.Second + time.Duration(nsec)), true
}

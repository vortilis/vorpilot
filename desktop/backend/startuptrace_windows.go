//go:build windows

// startuptrace_windows.go — OS-reported process creation time and CPU usage for
// probe A1.
//
// Windows is the platform this whole trace was written for: the interval between
// the double-click and the first Go statement is invisible from inside Go (the
// loader, antivirus scanning of the .exe, and every package init() all happen
// before main), and it is the only platform where that interval is suspected of
// being seconds long.

package backend

import (
	"time"

	"golang.org/x/sys/windows"
)

func processTimes() (created time.Time, kernel, user time.Duration, ok bool) {
	var creation, exit, kern, usr windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &creation, &exit, &kern, &usr); err != nil {
		return time.Time{}, 0, 0, false
	}
	return time.Unix(0, creation.Nanoseconds()), filetimeDuration(kern), filetimeDuration(usr), true
}

// filetimeDuration converts a FILETIME that holds an ELAPSED interval.
//
// Filetime.Nanoseconds() cannot be used here: it subtracts the 1601→1970 epoch
// offset, which is correct for an absolute timestamp (the creation time above)
// and produces a nonsensical ~-11644 day value for kernel/user times, which are
// counts of 100ns intervals consumed rather than a point in time.
func filetimeDuration(ft windows.Filetime) time.Duration {
	intervals := int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)
	return time.Duration(intervals * 100)
}

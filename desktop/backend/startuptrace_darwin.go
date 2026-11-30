//go:build darwin

// startuptrace_darwin.go — OS-reported process creation time and CPU usage for
// probe A1.
//
// macOS is the control group: the same probe on a platform where the symptom is
// absent is what turns a Windows number into a comparison. Gatekeeper assessment
// and code-signature validation on first launch are the local analogue of the
// antivirus scan suspected on Windows, so this interval is exactly the one worth
// putting side by side.

package backend

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

func processTimes() (created time.Time, kernel, user time.Duration, ok bool) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", os.Getpid())
	if err != nil {
		return time.Time{}, 0, 0, false
	}
	start := timevalTime(kp.Proc.P_starttime)

	// Reported separately from the creation time: a failure here costs the CPU
	// split, not the interval itself, and the interval is the point.
	var ru unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &ru); err != nil {
		return start, 0, 0, true
	}
	return start, timevalDuration(ru.Stime), timevalDuration(ru.Utime), true
}

func timevalTime(tv unix.Timeval) time.Time {
	return time.Unix(tv.Sec, int64(tv.Usec)*1000)
}

func timevalDuration(tv unix.Timeval) time.Duration {
	return time.Duration(tv.Sec)*time.Second + time.Duration(tv.Usec)*time.Microsecond
}

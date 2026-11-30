//go:build !windows && !darwin

// startuptrace_other.go — A1 is not implemented outside Windows and macOS.
//
// The probe answers "how long did the OS take to get us to main()", and the
// question is being asked about a Windows-only symptom with macOS as the control.
// Linux would need a third reader (/proc/self/stat's starttime against
// /proc/uptime, in clock ticks since boot) for a comparison nobody has asked for
// yet; A1 reports itself unavailable there rather than inventing a zero that
// would read as "the process started instantly".

package backend

import "time"

func processTimes() (created time.Time, kernel, user time.Duration, ok bool) {
	return time.Time{}, 0, 0, false
}

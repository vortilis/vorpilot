// Package session — exec_activity.go
//
// Atomic last-activity tracker for ExecSession. Used by the TTL reaper to
// decide idleness without taking any mutex on the session's hot I/O path.
//
// A single int64 stores unix-nanoseconds. Writes go through atomic.Int64.Store;
// reads through atomic.Int64.Load. Zero value means "no activity recorded"
// (caller treats as createdAt).
package session

import (
	"sync/atomic"
	"time"
)

// execActivity tracks last-activity timestamp for an ExecSession.
// Embedded into ExecSession so the zero value is immediately usable
// (no constructor change required).
type execActivity struct {
	lastActivityNanos atomic.Int64
}

// touchActivity records now() as the most recent activity timestamp.
// Safe for concurrent callers (atomic store).
func (ea *execActivity) touchActivity() {
	ea.lastActivityNanos.Store(time.Now().UnixNano())
}

// getLastActivity returns the most recent activity as time.Time.
// Returns time.Time{} (zero value) if no activity has ever been recorded.
func (ea *execActivity) getLastActivity() time.Time {
	n := ea.lastActivityNanos.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

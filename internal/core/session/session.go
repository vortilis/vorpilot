// Package session manages interactive sessions.
//
// Features:
// - Session interface - abstraction for all session types (port-forward, exec)
// - SessionType - session typing
// - Unified lifecycle management (Start/Stop/IsActive)
// - LastActivity tracking for the TTL reaper
//
// Main session types:
// - SessionTypePortForward - port-forward to pods (embedded/remote modes)
// - SessionTypeExec - interactive exec in containers
package session

import "time"

// Session is an abstract interactive session.
// All session types (port-forward, exec) must implement this interface.
//
// Session lifecycle:
// 1. Created via a constructor (NewPortForwardSession, NewExecSession, etc.)
// 2. Start() - start the session (set up resources, start goroutines)
// 3. IsActive() - check activity
// 4. Stop() - graceful shutdown (clean up resources, close connections)
type Session interface {
	// ID returns the unique session identifier
	ID() string

	// Type returns the session type (portforward, exec)
	Type() SessionType

	// Start starts the session
	// Must be idempotent - a repeated call returns an error
	Start() error

	// Stop stops the session and releases its resources
	// Must be idempotent - a repeated call does nothing
	Stop() error

	// IsActive reports whether the session is active
	IsActive() bool

	// LastActivity returns the most recent activity timestamp for this session.
	// Used by SessionManager's TTL reaper to decide idleness.
	//
	// Semantics per type:
	//   - Exec: max(createdAt, lastStdinAt, lastStdoutFlushAt)
	//   - PortForward: max(createdAt, lastSuccessfulConn)
	//
	// A zero time.Time means "no activity ever recorded" — implementations
	// must fall back to createdAt so reaper never sees a zero time.
	LastActivity() time.Time
}

// SessionType is the type of a session.
type SessionType string

const (
	// SessionTypePortForward - port-forward session
	SessionTypePortForward SessionType = "portforward"

	// SessionTypeExec - exec session
	SessionTypeExec SessionType = "exec"
)

// String returns the string form of the session type.
func (st SessionType) String() string {
	return string(st)
}

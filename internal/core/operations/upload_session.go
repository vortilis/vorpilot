// Package operations provides upload session structure.
//
// UploadSession represents one file upload session with state machine and temp file.
// Used for chunked file uploads with session-based approach for gRPC-Web compatibility.
package operations

import (
	"os"
	"sync"
	"time"
)

// SessionState represents the state of an upload session
type SessionState int

const (
	// SessionInitializing - first chunk received, session created
	SessionInitializing SessionState = iota
	// SessionReceiving - receiving data chunks
	SessionReceiving
	// SessionFinalizing - last chunk received, writing to pod
	SessionFinalizing
	// SessionCompleted - successfully completed
	SessionCompleted
	// SessionFailed - failed (error occurred)
	SessionFailed
)

// String returns string representation of SessionState
func (s SessionState) String() string {
	switch s {
	case SessionInitializing:
		return "INITIALIZING"
	case SessionReceiving:
		return "RECEIVING"
	case SessionFinalizing:
		return "FINALIZING"
	case SessionCompleted:
		return "COMPLETED"
	case SessionFailed:
		return "FAILED"
	default:
		return "UNKNOWN"
	}
}

// UploadSession represents one file upload session
type UploadSession struct {
	// Immutable fields (set on creation)
	sessionID       string
	clusterID       string
	namespace       string
	podName         string
	container       string
	destinationPath string
	fileName        string
	expectedSize    int64

	// State tracking
	state          SessionState
	createdAt      time.Time
	lastActivityAt time.Time

	// Data accumulation
	tempFile       *os.File
	tempFilePath   string
	bytesWritten   int64
	chunksReceived int

	// isLocalPath indicates session uses a local file path instead of temp file.
	// When true:
	//   - tempFile is nil (no temp file created)
	//   - tempFilePath points to original file on host (do NOT delete on cleanup)
	//   - bytesWritten == expectedSize from start (no chunks to accumulate)
	isLocalPath bool

	// Synchronization
	mu sync.RWMutex
}

// SessionID returns session ID (public accessor)
func (s *UploadSession) SessionID() string {
	return s.sessionID
}

// BytesWritten returns bytes written (thread-safe accessor)
func (s *UploadSession) BytesWritten() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bytesWritten
}

// Lock locks the session for external access
func (s *UploadSession) Lock() {
	s.mu.Lock()
}

// Unlock unlocks the session
func (s *UploadSession) Unlock() {
	s.mu.Unlock()
}

// RLock read-locks the session
func (s *UploadSession) RLock() {
	s.mu.RLock()
}

// RUnlock read-unlocks the session
func (s *UploadSession) RUnlock() {
	s.mu.RUnlock()
}

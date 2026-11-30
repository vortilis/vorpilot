// Package debug — sessions.go
//
// /debug/sessions endpoint. JSON list of every session registered in the
// SessionManager, including age, idle duration, and PF health-probe state.
// Used for on-call diagnosis of session leaks.
package debug

import (
	"encoding/json"
	"net/http"
	"time"

	"vortilis.com/vorpilot/internal/core/session"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// sessionDebugRow is the JSON shape returned by /debug/sessions. One row per
// registered session. ConsecutiveProbeErrors is PF-only (omitempty on exec).
type sessionDebugRow struct {
	ID                     string    `json:"id"`
	Type                   string    `json:"type"`
	Cluster                string    `json:"cluster,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
	LastActivity           time.Time `json:"last_activity"`
	AgeSeconds             int64     `json:"age_seconds"`
	IdleSeconds            int64     `json:"idle_seconds"`
	Active                 bool      `json:"active"`
	ConsecutiveProbeErrors int64     `json:"consecutive_probe_errors,omitempty"`
}

// handleSessions renders SessionManager state as JSON. Method handler on
// DebugServer so it has access to ds.sessionManager (wired via constructor).
//
// Holds no locks itself; sm.ListAll() takes RLock briefly for snapshot.
//
// Nil-guarded on ds.sessionManager: returns "[]" (empty JSON array) rather
// than panicking, so the handler is safe even if the debug server is
// constructed in a deployment shape that doesn't wire a SessionManager.
func (ds *DebugServer) handleSessions(w http.ResponseWriter, r *http.Request) {
	if ds.sessionManager == nil {
		// Defensive: embedded/test call path may omit; respond with empty array.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
		return
	}

	now := time.Now()
	all := ds.sessionManager.ListAll()
	rows := make([]sessionDebugRow, 0, len(all))

	for _, s := range all {
		row := sessionDebugRow{
			ID:           s.ID(),
			Type:         string(s.Type()),
			CreatedAt:    createdAtOf(s),
			LastActivity: s.LastActivity(),
			Active:       s.IsActive(),
		}
		if !row.CreatedAt.IsZero() {
			row.AgeSeconds = int64(now.Sub(row.CreatedAt).Seconds())
		}
		if !row.LastActivity.IsZero() {
			row.IdleSeconds = int64(now.Sub(row.LastActivity).Seconds())
		}

		switch sess := s.(type) {
		case *session.PortForwardSession:
			row.Cluster = sess.GetClusterName()
			row.ConsecutiveProbeErrors = sess.ConsecutiveProbeErrors()
		case *session.ExecSession:
			row.Cluster = sess.GetClusterName()
		}
		rows = append(rows, row)
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(rows); err != nil && ds.logger != nil {
		ds.logger.TypedErrorf(logpkg.LogTypeHTTP, "encode /debug/sessions: %v", err)
	}
}

// createdAtOf extracts CreatedAt via an interface probe so the helper does
// not depend on *session.ExecSession / *session.PortForwardSession concrete
// types. Every session type currently implements CreatedAt (shipped in RM-A);
// returning zero time for missing accessor leaves AgeSeconds=0, which the
// handler treats as "unknown".
func createdAtOf(s session.Session) time.Time {
	type hasCreated interface{ CreatedAt() time.Time }
	if hc, ok := s.(hasCreated); ok {
		return hc.CreatedAt()
	}
	return time.Time{}
}

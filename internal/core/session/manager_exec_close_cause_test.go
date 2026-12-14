// manager_exec_close_cause_test.go pins the cause each of the manager's closes
// records on an exec session (CloseCause) and on its terminal message — its
// client's Unregister, the idle reaper, Shutdown, the close of a removed or a
// changed cluster, a credential invalidation, the visibility closure — and
// that the first cause is the one kept.
package session

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"vortilis.com/vorpilot/internal/config"
)

// registerShell registers one TTY session on cluster "c", with an owner (the
// visibility closure only closes those), whose shell ends on the close keys.
func registerShell(t *testing.T, manager *SessionManager) *ExecSession {
	t.Helper()
	es := newShellSession(t, true, managerCloseGrace, &shellExecutor{})
	es.owner = Owner{User: "alice@test"}
	require.NoError(t, manager.Register(es))
	return es
}

// assertCause checks the session's cause and the one its terminal message
// carries.
func assertCause(t *testing.T, es *ExecSession, want ExecCloseCause) {
	t.Helper()
	cause, closing := es.CloseCause()
	require.True(t, closing, "the close has begun")
	assert.Equal(t, want, cause)

	var last *ExecOutputMessage
	deadline := time.After(2 * time.Second)
	for drained := false; !drained; {
		select {
		case msg, ok := <-es.OutputChan():
			if !ok {
				drained = true
				break
			}
			last = msg
		case <-deadline:
			t.Fatal("the output channel was not closed")
		}
	}
	require.NotNil(t, last, "a terminal message")
	assert.True(t, last.Closing, "made after the close began")
	assert.Equal(t, want, last.CloseCause)
}

func TestManagerCloses_RecordTheirCause(t *testing.T) {
	cases := map[string]struct {
		want  ExecCloseCause
		close func(t *testing.T, m *SessionManager, es *ExecSession)
	}{
		"its client": {ExecCloseRequested, func(t *testing.T, m *SessionManager, es *ExecSession) {
			require.NoError(t, m.Unregister(es.ID()))
		}},
		"shutdown": {ExecCloseShutdown, func(t *testing.T, m *SessionManager, _ *ExecSession) {
			require.NoError(t, m.Shutdown())
		}},
		"cluster removed": {ExecCloseClusterRemoved, func(t *testing.T, m *SessionManager, _ *ExecSession) {
			require.NoError(t, m.CloseSessionsForCluster("c"))
		}},
		"cluster changed": {ExecCloseClusterChanged, func(t *testing.T, m *SessionManager, _ *ExecSession) {
			require.NoError(t, m.CloseSessionsForChangedCluster("c"))
		}},
		"credentials changed": {ExecCloseCredentialsChanged, func(t *testing.T, m *SessionManager, _ *ExecSession) {
			require.NoError(t, m.CloseSessionsForClusterBefore("c", time.Time{}))
		}},
		"credentials changed, bounded": {ExecCloseCredentialsChanged, func(t *testing.T, m *SessionManager, _ *ExecSession) {
			require.NoError(t, m.CloseSessionsForClusterBeforeContext(context.Background(), "c", time.Time{}))
		}},
		"access changed": {ExecCloseAccessChanged, func(t *testing.T, m *SessionManager, _ *ExecSession) {
			unregistered := countUnregisters(t)
			require.Equal(t, 1, m.CloseExecSessionsWhere(func(SessionScope) bool { return true }))
			waitForUnregisters(t, unregistered, 1, 2*managerCloseGrace)
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			manager := NewSessionManager()
			es := registerShell(t, manager)
			_, closing := es.CloseCause()
			require.False(t, closing, "a live session is not closing")

			tc.close(t, manager, es)
			assertCause(t, es, tc.want)
		})
	}
}

func TestReapOnce_RecordsIdle(t *testing.T) {
	manager := setupReaperManager(t, &config.SessionsConfig{ExecIdleTTL: time.Millisecond, ReaperInterval: time.Minute})
	es := registerShell(t, manager)
	time.Sleep(10 * time.Millisecond) // idle past the TTL

	manager.reapOnce(context.Background())
	assertCause(t, es, ExecCloseIdle)
	assert.Equal(t, time.Millisecond, manager.ExecIdleTTL())
}

func TestExecIdleTTL_ZeroBeforeStart(t *testing.T) {
	assert.Zero(t, NewSessionManager().ExecIdleTTL())
}

// The first cause is kept: a later close, the stop's own included, does not
// replace it.
func TestBeginClose_KeepsTheFirstCause(t *testing.T) {
	es := newShellSession(t, true, 0, &shellExecutor{})
	es.beginClose(ExecCloseIdle)
	es.beginClose(ExecCloseShutdown)
	require.NoError(t, es.Stop())
	assertCause(t, es, ExecCloseIdle)
}

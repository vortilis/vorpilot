// manager_exec_close_test.go covers the manager's closes of several TTY exec
// sessions whose shells ignore the close keys: Shutdown, the cluster close, the
// idle reaper and the visibility closure stop them at once, so their close
// graces run side by side instead of adding up; the visibility closure still
// returns without waiting for any of them.
package session

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"vortilis.com/vorpilot/internal/config"
)

const managerCloseGrace = 400 * time.Millisecond

// registerIgnoringShells registers n TTY sessions on cluster "c" whose shells
// never end by themselves.
func registerIgnoringShells(t *testing.T, manager *SessionManager, n int, owner Owner) []*shellExecutor {
	t.Helper()
	shells := make([]*shellExecutor, n)
	for i := range shells {
		shells[i] = &shellExecutor{ignoreKeys: true}
		es := newShellSession(t, true, managerCloseGrace, shells[i])
		es.id = fmt.Sprintf("tty-%d", i)
		es.owner = owner
		require.NoError(t, manager.Register(es))
	}
	return shells
}

func assertAllCut(t *testing.T, shells []*shellExecutor) {
	t.Helper()
	for i, shell := range shells {
		assert.True(t, shell.cut.Load(), "session %d was not cut", i)
	}
}

func TestShutdown_ClosesTTYSessionsAtOnce(t *testing.T) {
	manager := NewSessionManager()
	shells := registerIgnoringShells(t, manager, 3, Owner{})

	start := time.Now()
	require.NoError(t, manager.Shutdown())
	assert.Less(t, time.Since(start), 2*managerCloseGrace, "one after another would take 3 graces")
	assertAllCut(t, shells)
}

func TestCloseSessionsForCluster_ClosesTTYSessionsAtOnce(t *testing.T) {
	manager := NewSessionManager()
	shells := registerIgnoringShells(t, manager, 3, Owner{})

	start := time.Now()
	require.NoError(t, manager.CloseSessionsForCluster("c"))
	assert.Less(t, time.Since(start), 2*managerCloseGrace, "one after another would take 3 graces")
	assertAllCut(t, shells)
	assert.Zero(t, manager.CountByType(SessionTypeExec))
}

func TestReapOnce_ClosesIdleTTYSessionsAtOnce(t *testing.T) {
	manager := setupReaperManager(t, &config.SessionsConfig{ExecIdleTTL: time.Millisecond, ReaperInterval: time.Minute})
	shells := registerIgnoringShells(t, manager, 3, Owner{})
	time.Sleep(10 * time.Millisecond) // idle past the TTL

	start := time.Now()
	manager.reapOnce(context.Background())
	assert.Less(t, time.Since(start), 2*managerCloseGrace, "one after another would take 3 graces")
	assertAllCut(t, shells)
	assert.Zero(t, manager.CountByType(SessionTypeExec))
}

func TestCloseExecSessionsWhere_LetsTTYShellsEndDetached(t *testing.T) {
	unregistered := countUnregisters(t)
	manager := NewSessionManager()
	shells := registerIgnoringShells(t, manager, 3, Owner{User: "alice@test"})

	start := time.Now()
	n := manager.CloseExecSessionsWhere(func(SessionScope) bool { return true })
	require.Equal(t, 3, n)
	assert.Less(t, time.Since(start), 100*time.Millisecond, "the caller does not wait for the graces")
	for i, shell := range shells {
		assert.False(t, shell.cut.Load(), "session %d was cut before its grace", i)
	}

	// The detached tail ends with one unregister per session, at once: about
	// one grace, not three.
	waitForUnregisters(t, unregistered, 3, 2*managerCloseGrace)
	assertAllCut(t, shells)
}

// countUnregisters counts the observeUnregister calls of the test, so it can
// wait for a detached close to end before the next test resets the hooks.
func countUnregisters(t *testing.T) *atomic.Int32 {
	t.Helper()
	var count atomic.Int32
	SetMetricHooks(nil, func(string, float64) { count.Add(1) }, nil)
	t.Cleanup(resetMetricHooksForTest)
	return &count
}

func waitForUnregisters(t *testing.T, count *atomic.Int32, want int32, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for count.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d detached closes ended within %s", count.Load(), want, within)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

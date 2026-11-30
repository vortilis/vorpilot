// pool_suspend_test.go — augmented coverage for the InformerPool
// soft-hold suspend/resume entry points (SuspendCluster / ResumeCluster /
// IsSuspended). These are the new sign-in-expiry storm-kill mechanics: suspend
// stops a cluster's reflectors (close stopCh) WITHOUT deleting the ManagedInformer
// entry (the indexer cache survives for stale display), and resume clears
// ONLY the soft-hold flag — it performs NO proactive watch rebuild (reconnect is
// the vorp frontend's job via re-subscribe). This file augments the
// baseline contract tests (which cover handleError's routing) by exercising the
// pool side the contracts mock out.
package informer

import (
	"testing"

	"vortilis.com/vorpilot/internal/kubernetes"
	"vortilis.com/vorpilot/pkg/logger"
)

func suspendTestPool(t testing.TB) *InformerPool {
	t.Helper()
	testLogger, err := logger.New(&logger.Config{Level: "DEBUG", Format: "text", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	clusterManager, err := kubernetes.NewClusterManager(nil, nil)
	if err != nil {
		t.Fatalf("cluster manager: %v", err)
	}
	pool := NewInformerPool(nil, clusterManager, testLogger)
	t.Cleanup(pool.cancel)
	return pool
}

// stopChClosed reports whether mi.stopCh has been closed (the reflector stop
// signal). A closed channel returns immediately on receive.
func stopChClosed(mi *ManagedInformer) bool {
	select {
	case <-mi.stopCh:
		return true
	default:
		return false
	}
}

// TestSuspendCluster_StopsReflectorsKeepsEntry verifies the soft-hold: each of the
// cluster's ManagedInformer entries has stopCh closed (reflector stopped — the
// storm kill) but the entry STAYS in p.informers (the indexer cache is retained
// for stale display, not Delete()d). Informers of OTHER clusters are untouched.
func TestSuspendCluster_StopsReflectorsKeepsEntry(t *testing.T) {
	pool := suspendTestPool(t)

	miA1 := &ManagedInformer{key: "cluster-a/pods", clusterName: "cluster-a", stopCh: make(chan struct{})}
	miA2 := &ManagedInformer{key: "cluster-a/services", clusterName: "cluster-a", stopCh: make(chan struct{})}
	miB := &ManagedInformer{key: "cluster-b/pods", clusterName: "cluster-b", stopCh: make(chan struct{})}
	pool.informers.Store(miA1.key, miA1)
	pool.informers.Store(miA2.key, miA2)
	pool.informers.Store(miB.key, miB)

	if err := pool.SuspendCluster("cluster-a"); err != nil {
		t.Fatalf("SuspendCluster: %v", err)
	}

	// Both cluster-a reflectors stopped.
	if !stopChClosed(miA1) || !stopChClosed(miA2) {
		t.Fatalf("SuspendCluster must close stopCh for ALL cluster-a informers (reflectors stopped)")
	}
	// cluster-b untouched (prefix match must be exact "clusterName/").
	if stopChClosed(miB) {
		t.Fatalf("SuspendCluster(cluster-a) must NOT stop cluster-b's reflector")
	}
	// Entries are KEPT (soft-hold keeps the indexer cache; contrast InvalidateCluster).
	if _, ok := pool.informers.Load("cluster-a/pods"); !ok {
		t.Fatalf("SuspendCluster must KEEP the ManagedInformer entry (cache retained for stale display)")
	}
	// And the cluster is marked suspended.
	if !pool.IsSuspended("cluster-a") {
		t.Fatalf("cluster-a must report IsSuspended==true after SuspendCluster")
	}
	if pool.IsSuspended("cluster-b") {
		t.Fatalf("cluster-b must report IsSuspended==false")
	}
}

// TestSuspendCluster_Idempotent verifies a second SuspendCluster on an already-
// suspended cluster is a no-op (returns nil, does not re-close an already-closed
// stopCh → no panic).
func TestSuspendCluster_Idempotent(t *testing.T) {
	pool := suspendTestPool(t)
	mi := &ManagedInformer{key: "cluster-x/pods", clusterName: "cluster-x", stopCh: make(chan struct{})}
	pool.informers.Store(mi.key, mi)

	if err := pool.SuspendCluster("cluster-x"); err != nil {
		t.Fatalf("first SuspendCluster: %v", err)
	}
	// Second call must short-circuit on the suspended flag BEFORE touching stopCh
	// again (a double close would panic).
	if err := pool.SuspendCluster("cluster-x"); err != nil {
		t.Fatalf("second SuspendCluster must be an idempotent no-op, got %v", err)
	}
	if !pool.IsSuspended("cluster-x") {
		t.Fatalf("cluster-x must stay suspended after the idempotent second call")
	}
}

// TestResumeCluster_ClearsFlagOnly verifies the scope guardrail:
// ResumeCluster clears ONLY the soft-hold flag (IsSuspended→false) and performs
// NO proactive watch rebuild — the suspended (stopCh-closed) entry is left exactly
// as-is for the frontend re-subscribe to replace lazily on the next GetOrCreate.
// We assert the flag flips and the still-stopped entry is untouched (not rebuilt,
// not deleted).
func TestResumeCluster_ClearsFlagOnly(t *testing.T) {
	pool := suspendTestPool(t)
	mi := &ManagedInformer{key: "cluster-r/pods", clusterName: "cluster-r", stopCh: make(chan struct{})}
	pool.informers.Store(mi.key, mi)

	_ = pool.SuspendCluster("cluster-r")
	if !pool.IsSuspended("cluster-r") {
		t.Fatalf("precondition: cluster-r must be suspended")
	}

	pool.ResumeCluster("cluster-r")

	// Flag cleared.
	if pool.IsSuspended("cluster-r") {
		t.Fatalf("ResumeCluster must clear the soft-hold flag (IsSuspended→false)")
	}
	// NO proactive rebuild: the entry is still present and its stopCh is still
	// closed (resume does not re-Run the reflector — that is the frontend's
	// re-subscribe job).
	val, ok := pool.informers.Load("cluster-r/pods")
	if !ok {
		t.Fatalf("ResumeCluster must NOT delete the entry (lazy replace on next GetOrCreate)")
	}
	if !stopChClosed(val.(*ManagedInformer)) {
		t.Fatalf("ResumeCluster must NOT re-establish the reflector (no backend rebuild — frontend re-subscribes)")
	}
}

// TestResumeCluster_Idempotent verifies resuming a never-suspended (or already-
// resumed) cluster is a harmless no-op.
func TestResumeCluster_Idempotent(t *testing.T) {
	pool := suspendTestPool(t)
	pool.ResumeCluster("never-suspended") // must not panic
	if pool.IsSuspended("never-suspended") {
		t.Fatalf("a never-suspended cluster must report IsSuspended==false")
	}
}

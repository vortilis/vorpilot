// cancel_interactive_signin_test.go — coverage for the ClusterManager.CancelAllSignIn
// nil-safe delegate over the execauth Engine's CancelAllForCluster seam
// (formerly an interactive-only sign-in cancel delegate).
package kubernetes

import (
	"context"
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes/execauth"
)

// TestCancelAllSignIn_NilSafe verifies the wrapper is a no-op (no panic) when there
// is no exec-auth engine (embedded / non-exec CM) and on a nil CM receiver —
// mirroring the nil-safety contract of the other engine delegates. The delegate now
// SIGKILLs ALL in-flight launches for the cluster (engine.CancelAllForCluster),
// not only the interactive browser sign-in.
func TestCancelAllSignIn_NilSafe(t *testing.T) {
	cm := newTestCM(t) // execAuthEngine == nil
	cm.CancelAllSignIn("any-cluster")

	var nilCM *ClusterManager
	nilCM.CancelAllSignIn("any-cluster")
}

// TestCancelAllSignIn_DelegatesToEngine — the augmentation for the live
// delegation branch (cluster_auth_detect.go:297): with a real exec-auth engine wired
// in, CancelAllSignIn must delegate to engine.CancelAllForCluster. With an empty
// registry the delegate is a no-op (no live launch, no panic) — exactly the
// reconnect-before-any-launch ordering. The kill-every-launch behaviour itself is
// pinned at the engine layer (TestEngine_CancelAllForCluster_*).
func TestCancelAllSignIn_DelegatesToEngine(t *testing.T) {
	cm := newTestCM(t)
	cm.execAuthEngine = execauth.NewEngine(context.Background(), 30*time.Second, 30*time.Second, time.Second, nil)
	t.Cleanup(cm.execAuthEngine.Shutdown)

	// Delegation reaches engine.CancelAllForCluster; an empty registry → no-op.
	cm.CancelAllSignIn("empty-cluster")
}

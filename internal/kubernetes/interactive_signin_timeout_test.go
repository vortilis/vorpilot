// interactive_signin_timeout_test.go — coverage for the async-probe
// sign-in budget: InteractiveSignInTimeout() must return the engine's interactive
// timeout (a generous, minutes-scale value) so a slow browser sign-in cannot
// expire the probe's request deadline before the post-sign-in API call.
package kubernetes

import (
	"testing"
	"time"

	"vortilis.com/vorpilot/internal/kubernetes/execauth"
)

func TestInteractiveSignInTimeout(t *testing.T) {
	cm := newTestCM(t)

	got := cm.InteractiveSignInTimeout()
	if want := execauth.InteractiveTimeout(); got != want {
		t.Fatalf("InteractiveSignInTimeout() = %v, want passthrough of execauth.InteractiveTimeout() = %v", got, want)
	}
	// Far larger than the old 5s probe budget — a browser sign-in takes minutes,
	// and the probe's restConfig.Timeout must cover it plus the API GET.
	if got < 60*time.Second {
		t.Fatalf("InteractiveSignInTimeout() = %v is too small for an interactive browser sign-in", got)
	}

	// nil-receiver safe (reads process config, not receiver state).
	var nilCM *ClusterManager
	_ = nilCM.InteractiveSignInTimeout()
}

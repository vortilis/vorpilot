// app_portforward.go is the seam through which an extension brings remote
// port-forward into a Scout process: its data plane — the
// remote session manager, installed as the session manager's owner of external
// sessions, and the service SessionService.SetRemotePortForward routes remote
// Create, Attach, List and Close to — and whatever control plane the extension
// runs beside it. The registry invariants — admission fences, the reaper,
// credential rotation, shutdown — stay in core/session. Which processes run
// what, their settings and their readiness are the extension's: the core only
// starts and stops the runtime and hands it what it may use.
//
// The free core has no PortForwardProvider: remote port-forward stays disabled
// — CreatePortForward(REMOTE) and AttachPortForward answer FailedPrecondition.
package app

import (
	"context"
	"errors"

	"github.com/prometheus/client_golang/prometheus"

	"vortilis.com/vorpilot/internal/config"
	"vortilis.com/vorpilot/internal/core/session"
	"vortilis.com/vorpilot/internal/service"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// PortForwardRuntime is what a PortForwardProvider runs for the life of an App.
//
//   - Start runs the background work once, before ClusterManager starts, and
//     returns a channel for a fatal error; a nil channel when there is nothing
//     to run.
//   - Stop is idempotent and safe before Start. It releases what building the
//     runtime opened and waits for what Start started. It is called after
//     SessionManager.Shutdown, so remote sessions are finalized while what the
//     runtime opened is still open; also on the construction-error path and
//     when ClusterManager fails to start.
//
// Not Instance.Wire / Runtime: those start after ClusterManager and stop
// before the sessions.
type PortForwardRuntime interface {
	Start(ctx context.Context) <-chan error
	Stop()
}

// ReadinessRegistrar adds a named readiness check (/readyz/<name>) to the health
// server (SCOUT_HEALTH_PORT), or to the debug server when no health server runs:
// check answers "READY" or a reason code, and must not block.
// Register only while the runtime is built (inside PortForward, before Run):
// the server's routes cannot change while it serves. A name registered twice
// keeps its first check.
type ReadinessRegistrar interface {
	ConfigureReadiness(name string, check func() string)
}

// PortForwardDeps is what building a PortForwardRuntime may use. Licence is nil
// without one; Instance — the extension's per-App part — is nil where
// Prepare returned none; Readiness is nil with neither a health nor a debug server. ClusterManagerReady is
// true once the core itself started ClusterManager; where the extension starts
// it (Instance.StartsClusterManager), this stays false. Metrics is the process's metrics
// registry (served on /metrics) when the application metrics are enabled, nil
// otherwise; the runtime registers its own collectors there, named under
// Config.Metrics.Namespace, while it is built.
type PortForwardDeps struct {
	Config              *config.Config
	Sessions            *session.SessionManager
	SessionService      *service.SessionService
	Licence             Licence
	Instance            Instance
	Readiness           ReadinessRegistrar
	Metrics             prometheus.Registerer
	ClusterManagerReady func() bool
	Log                 *logpkg.Logger
}

// PortForwardProvider is implemented by an Extension that brings remote
// port-forward. It is asked once per App, whatever the role; a nil runtime
// with a nil error is refused — where remote port-forward does not apply a
// provider returns a runtime that does nothing.
type PortForwardProvider interface {
	PortForward(deps PortForwardDeps) (PortForwardRuntime, error)
}

// buildPortForwardRuntime returns the extension's runtime, or nil — remote
// port-forward disabled — when the extension provides none.
func buildPortForwardRuntime(ext Extension, deps PortForwardDeps) (PortForwardRuntime, error) {
	provider, ok := ext.(PortForwardProvider)
	if !ok {
		return nil, nil
	}
	runtime, err := provider.PortForward(deps)
	if err != nil {
		return nil, err
	}
	if isNilValue(runtime) {
		return nil, errors.New("extension returned no port-forward runtime")
	}
	return runtime, nil
}

// Package app - app_shutdown.go
//
// Graceful shutdown orchestrator for Scout App.
//
// Shutdown order is load-bearing:
//  1. Close embedded gRPC connection (stop new client requests)
//  2. The extension runtime's first phase (Runtime.Stop, extension.go): its
//     background work ends and is waited for (sync point: none of it still
//     uses what step 8 closes)
//  3. Stop License subsystem (validator, secret watcher, license watcher)
//  4. Stop debug, metrics and health servers, metrics collector
//  5. Stop WatchService (before ClusterManager — CRD cache cleanup)
//  6. Stop pool chain (SM → AggregatorPool → PollerPool → InformerPool)
//  7. Stop SessionManager + UploadSessionManager (BEFORE gRPC server so
//     active sessions drain gracefully)
//  8. Stop gRPC server, then the extension runtime's second phase
//     (Runtime.Close: what open streams still used — after they drained),
//     close bufListener
//  9. Stop ClientPool, then ClusterManager
//  10. Close logger (last)
package app

import (
	"context"
	"fmt"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Shutdown stops the application gracefully.
func (a *App) Shutdown() error {
	a.logger.TypedInfo(logpkg.LogTypeSystem, "Performing graceful shutdown")
	a.closeRequestIngress()
	a.stopExtension()
	a.stopLicence()
	a.stopObservability()
	a.stopWatchAndPools()
	a.stopSessionSubsystems()
	a.stopGRPCSubsystems()
	a.stopKubernetesSubsystems()

	if err := a.logger.Close(); err != nil {
		return fmt.Errorf("failed to close logger: %w", err)
	}
	return nil
}

func (a *App) closeRequestIngress() {
	// Close the embedded connection BEFORE stopping the server
	// The order matters:
	// 1. Close the connection (the client stops new requests)
	// 2. Stop the server (graceful stop for active streams)
	// 3. Close bufListener (defense in depth)
	if a.embeddedConn != nil {
		a.logger.TypedInfo(logpkg.LogTypeGRPC, "Closing embedded gRPC connection")
		if err := a.embeddedConn.Close(); err != nil {
			a.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{"error": err.Error()}).Warn("Failed to close embedded connection")
		} else {
			a.logger.TypedInfo(logpkg.LogTypeGRPC, "Embedded connection closed successfully")
		}
	}
}

// stopExtension ends the extension runtime's background work (Runtime.Stop)
// before the licence and the session subsystems, so none of its work runs into
// a SessionManager shutting down; its clients close after the gRPC server
// drained (stopGRPCSubsystems).
func (a *App) stopExtension() {
	if a.extension == nil {
		return
	}
	a.extension.Stop()
	a.logger.TypedInfo(logpkg.LogTypeAuth, "Extension runtime stopped")
}

// stopLicence ends the licence's background work and waits for it.
func (a *App) stopLicence() {
	if a.licence != nil {
		a.licence.Stop()
	}
}

func (a *App) stopObservability() {
	// Stop the debug server
	if a.debugServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		if err := a.debugServer.Shutdown(ctx); err != nil {
			a.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to shutdown debug server")
		} else {
			a.logger.TypedInfo(logpkg.LogTypeSystem, "Debug server stopped")
		}
	}

	if a.metricsServer != nil {
		if err := a.metricsServer.Stop(); err != nil {
			a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{"error": err.Error()}).Error("Failed to stop metrics server")
		}
	}
	if a.healthServer != nil {
		if err := a.healthServer.Stop(); err != nil {
			a.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to stop health server")
		}
	}

	// Stop the metrics collector
	if a.metricsCollector != nil {
		if err := a.metricsCollector.Stop(); err != nil {
			a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{"error": err.Error()}).Error("Failed to stop metrics collector")
		} else {
			a.logger.TypedInfo(logpkg.LogTypeSystem, "Metrics collector stopped")
		}
	}
}

func (a *App) stopWatchAndPools() {
	// Before the ClusterManager: Close unregisters the store's invalidation
	// callbacks there.
	if a.metricsStore != nil {
		a.metricsStore.Close()
	}
	// Stop the WatchService (clears the CRD cache and unregisters the callback)
	// IMPORTANT: do this BEFORE stopping ClusterManager
	if a.watchService != nil {
		a.watchService.Stop()
		a.logger.TypedInfo(logpkg.LogTypeSystem, "WatchService stopped")
	}

	// Stop the pools (SM → AggregatorPool → PollerPool → InformerPool)
	a.shutdownPools()
}

func (a *App) stopSessionSubsystems() {
	// Stop the SessionManager (exec, port-forward sessions)
	// IMPORTANT: do this BEFORE stopping the gRPC server, so active sessions
	// can finish gracefully
	if a.sessionManager != nil {
		// Stop reaper BEFORE Shutdown so no new reap races the shutdown path.
		// Idempotent — no-op if Start was never called.
		a.sessionManager.Stop()
		a.logger.TypedInfo(logpkg.LogTypeSession, "SessionManager reaper stopped")

		if err := a.sessionManager.Shutdown(); err != nil {
			a.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{"error": err.Error()}).Error("Failed to shutdown session manager")
		} else {
			a.logger.TypedInfo(logpkg.LogTypeSystem, "SessionManager stopped")
		}
	}
	if a.portForwardRuntime != nil {
		a.portForwardRuntime.Stop()
		a.logger.TypedInfo(logpkg.LogTypeSystem, "Port-forward control runtime stopped")
	}

	// Stop the UploadSessionManager (upload sessions)
	// IMPORTANT: do this BEFORE stopping the gRPC server, so active upload sessions
	// can finish gracefully and temp files are removed
	if a.uploadSessionManager != nil {
		a.uploadSessionManager.Stop()
		a.logger.TypedInfo(logpkg.LogTypeSystem, "UploadSessionManager stopped")
	}
}

func (a *App) stopGRPCSubsystems() {
	// Stop the gRPC server
	a.server.Stop()
	if a.extension != nil {
		a.extension.Close()
		a.logger.TypedInfo(logpkg.LogTypeSystem, "Extension runtime closed")
	}

	// Close bufListener explicitly (defense in depth)
	// Technically not needed, since server.Stop() already closed the listener,
	// but done for explicit resource management
	if a.bufListener != nil {
		a.logger.TypedInfo(logpkg.LogTypeGRPC, "Closing buffconn listener")
		if err := a.bufListener.Close(); err != nil {
			// An "already closed" error is expected and fine
			a.logger.TypedWithFields(logpkg.LogTypeGRPC, map[string]any{"error": err.Error()}).Debug("BuffListener close returned error (expected if already closed)")
		} else {
			a.logger.TypedInfo(logpkg.LogTypeGRPC, "BuffListener closed successfully")
		}
	}
}

func (a *App) stopKubernetesSubsystems() {
	// Stop the ClientPool (Kubernetes clients)
	// IMPORTANT: do this BEFORE clusterManager, to close all client connections
	if a.clientPool != nil {
		a.clientPool.Stop()
		a.logger.TypedInfo(logpkg.LogTypeKubernetes, "ClientPool stopped")
	}

	// Stop the ClusterManager
	a.clusterManagerReady.Store(false)
	if err := a.clusterManager.Stop(); err != nil {
		a.logger.TypedWithFields(logpkg.LogTypeKubernetes, map[string]any{
			"error": err.Error(),
		}).Error("Failed to stop cluster manager")
	} else {
		a.logger.TypedInfo(logpkg.LogTypeKubernetes, "ClusterManager stopped")
	}
}

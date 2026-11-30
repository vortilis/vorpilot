// Package app - app_run.go
//
// Application runtime entrypoints:
//   - Run: standard startup with OS signal handling (SIGINT/SIGTERM)
//   - RunWithContext: embedded-mode startup driven by external context
//   - runWithSignals: shared loop that orchestrates subsystem start/stop
//     ordering and blocks until shutdown is triggered (signal or context);
//     on a signal it first hands work over and serves for the shutdown delay
//     (drainBeforeShutdown)
package app

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	pbv1 "vortilis.com/vorpilot/gen/go/scout/v1"
	"vortilis.com/vorpilot/internal/version"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// Run starts the application.
func (a *App) Run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Create a channel to receive OS signals
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	return a.runWithSignals(ctx, sigChan)
}

// RunWithContext starts the application with an external context.
// Used for embedded mode, where the lifecycle is managed from outside.
//
// It does not listen for OS signals; it stops when the context is cancelled.
//
// Example:
//
//	ctx, cancel := context.WithCancel(context.Background())
//	go app.RunWithContext(ctx)
//	// ...
//	cancel() // graceful shutdown
func (a *App) RunWithContext(ctx context.Context) error {
	return a.runWithSignals(ctx, nil)
}

// runWithSignals is the internal start function, with optional signal listening.
func (a *App) runWithSignals(ctx context.Context, sigChan <-chan os.Signal) error {
	a.logger.TypedWithContext(ctx, logpkg.LogTypeSystem).
		WithField("version", version.Version).
		Info("Starting Scout application")

	portForwardErrChan := a.startPortForwardRuntime(ctx)
	if err := a.startClusterManager(ctx); err != nil {
		return err
	}
	a.logClusterSummary(ctx)
	// Before the licence and the gRPC server: the extension starts its
	// background work, so the first request already finds it
	// running.
	a.startExtension(ctx)
	a.startLicence(ctx)
	a.startMetricsCollector(ctx)
	a.startMetricsServer(ctx)
	a.startClusterSizeSampler(ctx)
	healthErrChan := a.startHealthServer(ctx)
	debugErrChan := a.startDebugServer(ctx)
	a.startSessionLifecycle(ctx)
	serverErrChan := a.startGRPCServer(ctx)

	if err := a.waitForTermination(ctx, sigChan, serverErrChan, portForwardErrChan, debugErrChan, healthErrChan); err != nil {
		return err
	}
	if sigChan != nil {
		a.drainBeforeShutdown(ctx, sigChan)
	}

	a.logger.TypedWithContext(ctx, logpkg.LogTypeSystem).Info("Shutting down Scout application")
	return nil
}

// drainBeforeShutdown is a standalone Scout's handover on the shutdown signal,
// before the caller's context ends and the shutdown proper begins: the
// extension hands its work to another replica (Runtime.BeginShutdown), then
// the process keeps serving for the shutdown delay — Kubernetes takes a
// replaced pod out of its Services when the signal comes, and the proxy in
// front of Scout learns of that later. A second signal, or the context, ends
// the wait. Not used embedded: the host owns that lifecycle.
func (a *App) drainBeforeShutdown(ctx context.Context, sigChan <-chan os.Signal) {
	if a.extension != nil {
		a.extension.BeginShutdown()
	}
	delay := a.config.Server.ShutdownDelay
	if delay <= 0 {
		return
	}
	a.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{"delay": delay.String()}).
		Info("Serving for the shutdown delay before shutting down")
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	case sig := <-sigChan:
		a.logger.TypedWithFields(logpkg.LogTypeSystem, map[string]any{"signal": sig.String()}).
			Info("Second shutdown signal, shutting down without waiting for the delay")
	}
}

func (a *App) startPortForwardRuntime(ctx context.Context) <-chan error {
	if a.portForwardRuntime == nil {
		return nil
	}
	return a.portForwardRuntime.Start(ctx)
}

// startClusterManager starts ClusterManager directly, except where the
// extension starts it itself (Instance.StartsClusterManager).
func (a *App) startClusterManager(ctx context.Context) error {
	if a.extensionStartsClusterManager {
		return nil
	}
	if err := a.clusterManager.Start(ctx); err != nil {
		if a.portForwardRuntime != nil {
			a.portForwardRuntime.Stop()
		}
		a.logger.TypedWithContext(ctx, logpkg.LogTypeKubernetes).
			WithField("error", err.Error()).
			Error("Failed to start cluster manager")
		return fmt.Errorf("failed to start cluster manager: %w", err)
	}
	a.clusterManagerReady.Store(true)
	a.logger.TypedInfo(logpkg.LogTypeKubernetes, "ClusterManager started (direct lifecycle)")
	return nil
}

func (a *App) logClusterSummary(ctx context.Context) {
	clusters := a.clusterManager.ListClusters()
	healthyCount := 0
	for _, cluster := range clusters {
		if cluster.Status == pbv1.ClusterStatus_CLUSTER_STATUS_HEALTHY {
			healthyCount++
		}
	}
	a.logger.TypedWithContext(ctx, logpkg.LogTypeKubernetes).WithFields(map[string]interface{}{
		"total_clusters":   len(clusters),
		"healthy_clusters": healthyCount,
		"current_cluster":  a.clusterManager.GetCurrentCluster(),
	}).Info("Cluster manager initialized")
}

// startExtension runs the extension's runtime (Runtime.Start, extension.go).
// A no-op in the free core.
func (a *App) startExtension(ctx context.Context) {
	if a.extension == nil {
		return
	}
	a.extension.Start(ctx)
	a.logger.TypedInfo(logpkg.LogTypeAuth, "Extension runtime started")
}

// startLicence runs the licence's background work (watchers, validators,
// observer, expiry tick). A no-op without a licence.
func (a *App) startLicence(ctx context.Context) {
	if a.licence != nil {
		a.licence.Start(ctx)
	}
}

func (a *App) startMetricsCollector(ctx context.Context) {
	if a.metricsCollector == nil {
		return
	}
	if err := a.metricsCollector.Start(); err != nil {
		a.logger.TypedWithContext(ctx, logpkg.LogTypeMetrics).WithField("error", err.Error()).Error("Failed to start metrics collector")
		return
	}
	a.logger.TypedInfo(logpkg.LogTypeMetrics, "Metrics collector started")
}

// startMetricsServer serves /metrics on SCOUT_METRICS_PORT. A failure
// to listen is logged, not fatal: observability must not take Scout down.
func (a *App) startMetricsServer(ctx context.Context) {
	if a.metricsServer == nil {
		return
	}
	go func() {
		if err := a.metricsServer.Start(ctx); err != nil {
			a.logger.TypedWithFields(logpkg.LogTypeMetrics, map[string]any{"error": err.Error()}).Error("Metrics server failed")
		}
	}()
}

// startHealthServer serves the readiness checks on SCOUT_HEALTH_PORT. A failure
// to listen ends the process, like the debug server's: a probe against a port
// nobody serves only answers "connection refused", and a pod left NotReady
// with nothing restarting it would hide the cause.
func (a *App) startHealthServer(ctx context.Context) <-chan error {
	if a.healthServer == nil {
		return nil
	}
	errCh := make(chan error, 1)
	go func() {
		if err := a.healthServer.Start(ctx); err != nil {
			errCh <- err
		}
	}()
	return errCh
}

func (a *App) startDebugServer(ctx context.Context) <-chan error {
	if a.debugServer == nil {
		return nil
	}
	errCh := make(chan error, 1)
	go func() {
		if err := a.debugServer.Start(ctx); err != nil && err != context.Canceled {
			errCh <- err
		}
	}()
	a.logger.TypedInfof(logpkg.LogTypeHTTP, "Debug server started on port %d", a.config.Debug.Port)
	return errCh
}

func (a *App) startSessionLifecycle(ctx context.Context) {
	a.sessionManager.Start(ctx, &a.config.Lifecycle.Sessions, a.logger)
	if a.sessionService != nil {
		a.sessionService.RegisterReaperNotifyHook(a.sessionManager)
	}
}

func (a *App) startGRPCServer(ctx context.Context) <-chan error {
	errCh := make(chan error, 1)
	go func() {
		if err := a.server.Start(ctx); err != nil && err != context.Canceled {
			errCh <- err
		}
	}()
	return errCh
}

func (a *App) waitForTermination(
	ctx context.Context,
	sigChan <-chan os.Signal,
	serverErrChan, portForwardErrChan, debugErrChan, healthErrChan <-chan error,
) error {
	if sigChan == nil {
		return a.waitForContextTermination(ctx, serverErrChan, portForwardErrChan, debugErrChan, healthErrChan)
	}
	select {
	case sig := <-sigChan:
		a.logger.TypedWithContext(ctx, logpkg.LogTypeSystem).WithField("signal", sig.String()).Info("Received shutdown signal")
		return nil
	case err := <-serverErrChan:
		return a.logRuntimeError(ctx, logpkg.LogTypeGRPC, "gRPC server error", err)
	case err := <-portForwardErrChan:
		return a.logRuntimeError(ctx, logpkg.LogTypeGRPC, "Port-forward control runtime error", err)
	case err := <-debugErrChan:
		return a.logRuntimeError(ctx, logpkg.LogTypeHTTP, "Debug server error", err)
	case err := <-healthErrChan:
		return a.logRuntimeError(ctx, logpkg.LogTypeHTTP, "Health server error", err)
	}
}

func (a *App) waitForContextTermination(
	ctx context.Context,
	serverErrChan, portForwardErrChan, debugErrChan, healthErrChan <-chan error,
) error {
	select {
	case <-ctx.Done():
		a.logger.TypedWithContext(ctx, logpkg.LogTypeSystem).Info("Context cancelled, shutting down")
		return nil
	case err := <-serverErrChan:
		return a.logRuntimeError(ctx, logpkg.LogTypeGRPC, "gRPC server error", err)
	case err := <-portForwardErrChan:
		return a.logRuntimeError(ctx, logpkg.LogTypeGRPC, "Port-forward control runtime error", err)
	case err := <-debugErrChan:
		return a.logRuntimeError(ctx, logpkg.LogTypeHTTP, "Debug server error", err)
	case err := <-healthErrChan:
		return a.logRuntimeError(ctx, logpkg.LogTypeHTTP, "Health server error", err)
	}
}

func (a *App) logRuntimeError(ctx context.Context, logType string, message string, err error) error {
	a.logger.TypedWithContext(ctx, logType).WithField("error", err.Error()).Error(message)
	return err
}

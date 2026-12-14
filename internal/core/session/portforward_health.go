// Package session - PortForward Health Check implementation
//
// Health check for port-forward sessions.
// Hybrid approach: passive monitoring + SPDY probe on demand.
//
// Architecture:
// - recordConnectionStart/End() - passive tracking of real connections
// - passiveHealthCheck() - analysis of real connection statistics
// - probeSPDYConnection() - active SPDY check (idle sessions only)
// - performHealthCheck() - combines the passive and active checks
// - runHealthCheck() - periodic health check in a background goroutine
//
// Passive monitoring works for both modes (embedded/remote).
// The SPDY probe is used only for idle sessions (no traffic).
package session

import (
	"context"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"k8s.io/client-go/tools/portforward"
)

const (
	// DefaultHealthCheckInterval - interval between passive health checks
	DefaultHealthCheckInterval = 30 * time.Second

	// DefaultHealthCheckTimeout - timeout for a health check
	DefaultHealthCheckTimeout = 5 * time.Second

	// DefaultSPDYProbeInterval - interval between active SPDY probes
	DefaultSPDYProbeInterval = 5 * time.Minute

	// DefaultIdleThreshold - idle threshold (past it the session counts as idle)
	DefaultIdleThreshold = 10 * time.Minute

	// DefaultMaxConsecutiveProbeErrors - maximum consecutive SPDY probe errors
	DefaultMaxConsecutiveProbeErrors = 3
)

// ============= Passive Monitoring (Connection Tracking) =============

// recordConnectionStart marks the start of a new connection.
//
// Called at the start of handleConnection() (embedded) or AttachPortForward (remote).
// Increments the activeConnections and totalConnections counters.
func (pfs *PortForwardSession) recordConnectionStart() {
	active := atomic.AddInt32(&pfs.activeConnections, 1)
	total := atomic.AddInt64(&pfs.totalConnections, 1)
	// TODO: Add proper logging
	_ = active
	_ = total
	// log.Printf("[Health] Session %s: Connection started (active=%d, total=%d)", pfs.id, active, total)
}

// recordConnectionEnd marks the end of a connection.
//
// Called at the end of handleConnection() (embedded) or AttachPortForward (remote).
// Updates the statistics:
// - Decrements activeConnections
// - If err == nil or io.EOF → counted as success (updates lastSuccessfulConn)
// - If err != nil → counted as an error (increments errorConnections)
func (pfs *PortForwardSession) recordConnectionEnd(err error) {
	active := atomic.AddInt32(&pfs.activeConnections, -1)

	pfs.healthMu.Lock()
	defer pfs.healthMu.Unlock()

	if err == nil || err == io.EOF {
		// The connection ended successfully
		pfs.lastSuccessfulConn = time.Now()
		pfs.lastConnectionError = nil
		// TODO: Add proper logging
		_ = active
		// log.Printf("[Health] Session %s: Connection ended successfully (active=%d)", pfs.id, active)
	} else {
		// The connection ended with an error
		errors := atomic.AddInt64(&pfs.errorConnections, 1)
		pfs.lastConnectionError = err
		// TODO: Add proper logging
		_ = errors
		// log.Printf("[Health] Session %s: Connection ended with error (active=%d, errors=%d): %v", pfs.id, active, errors, err)
	}
}

// passiveHealthCheck runs the passive check based on connection statistics.
//
// Logic:
// 1. If there are active connections → Healthy
// 2. If there were successful connections recently (< 5 min) → Healthy
// 3. If the session was just created (< 2 min) and has no connections → Unknown, no probe needed
// 4. If the session has been idle for long (0 connections ever and > 2 min) → Unknown, probe needed
// 5. If there were no connections for long (> 10 min) → Unknown, probe needed
// 6. If the error rate is > 50% → Degraded, probe needed
// 7. Otherwise → Healthy
//
// Returns (status, needsProbe).
// needsProbe = true means an active SPDY probe is needed for an exact status.
func (pfs *PortForwardSession) passiveHealthCheck() (HealthStatus, bool) {
	pfs.healthMu.RLock()
	sessionAge := time.Since(pfs.createdAt)
	pfs.healthMu.RUnlock()

	// Check 1: active connections
	activeConns := atomic.LoadInt32(&pfs.activeConnections)
	if activeConns > 0 {
		return HealthStatusHealthy, false // No probe needed - there is active traffic
	}

	// Check 2: recent successful connections
	pfs.healthMu.RLock()
	lastSuccessTime := pfs.lastSuccessfulConn
	pfs.healthMu.RUnlock()

	if !lastSuccessTime.IsZero() {
		timeSinceLastSuccess := time.Since(lastSuccessTime)
		if timeSinceLastSuccess < 5*time.Minute {
			return HealthStatusHealthy, false // There was successful traffic recently
		}

		// No traffic for long - a probe is needed
		if timeSinceLastSuccess > DefaultIdleThreshold {
			return HealthStatusUnknown, true // Session idle - an SPDY probe is needed
		}
	}

	// Check 3: the session was just created (< 2 min) and never had connections
	totalConns := atomic.LoadInt64(&pfs.totalConnections)
	if totalConns == 0 {
		if sessionAge < 2*time.Second {
			// The session was just created - give the first connections time
			// Do not probe too early
			return HealthStatusUnknown, false
		}
		// The session was created long ago but has no connections - a probe is needed
		return HealthStatusUnknown, true
	}

	// Check 4: Error rate check
	errorConns := atomic.LoadInt64(&pfs.errorConnections)
	if totalConns > 0 {
		errorRate := float64(errorConns) / float64(totalConns)
		if errorRate > 0.5 {
			// High error rate - but the pod may have recovered
			return HealthStatusDegraded, true // A probe is needed to check
		}
	}

	return HealthStatusHealthy, false
}

// ============= Active Monitoring (SPDY Probe) =============

// probeSPDYConnection checks SPDY connectivity to the pod.
//
// Creates a temporary SPDY connection to the pod via the K8s API and closes it at once.
// This checks that:
// - The K8s API is reachable
// - The pod exists
// - The SPDY protocol works
// - Network connectivity is fine
//
// The same for embedded and remote modes - it checks the shared part (SPDY).
//
// The probe dials with the session's current access (currentRestConfig): the
// eager config it was opened with, or — where the credential may change while
// the session lives (a remote cluster's, a direct cluster's client certificate
// in files) — the one resolved for this probe, so an idle listener does not
// accrue failures from an old credential.
func (pfs *PortForwardSession) probeSPDYConnection(ctx context.Context) error {
	restConfig, err := pfs.currentRestConfig(ctx)
	if err != nil {
		return fmt.Errorf("resolve current Kubernetes access: %w", err)
	}
	serverURL, err := podPortForwardURL(restConfig, pfs.namespace, pfs.resolvedPodName)
	if err != nil {
		return fmt.Errorf("failed to parse API server URL: %w", err)
	}

	// Bind the upgrade itself to the probe deadline. A detached Dial goroutine
	// could leave a late successful tunnel unclosed after the caller times out.
	dialer, err := createContextSPDYDialer(ctx, serverURL, restConfig)
	if err != nil {
		return fmt.Errorf("create SPDY probe dialer: %w", err)
	}
	conn, _, err := dialer.Dial(portforward.PortForwardProtocolV1Name)
	if err != nil {
		return fmt.Errorf("SPDY dial failed: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("SPDY dial timeout: %w", err)
	}
	return nil
}

// performHealthCheck runs the hybrid health check.
//
// Called periodically from the runHealthCheck() goroutine.
//
// Hybrid approach:
// 1. Passive check first (analysis of real connection statistics)
// 2. If the passive check says "probe needed" (idle session) → SPDY probe
// 3. Updates the health status from the results
//
// Updates:
// - healthStatus (healthy/unhealthy/degraded/unknown)
// - lastHealthCheck (time of the check)
// - lastHealthy (time of the last healthy)
// - healthCheckErr (the error, if any)
func (pfs *PortForwardSession) performHealthCheck(forceProbe bool) {
	// Update last check time
	pfs.healthMu.Lock()
	pfs.lastHealthCheck = time.Now()
	pfs.healthMu.Unlock()

	// Step 1: Passive check (always)
	status, needsProbe := pfs.passiveHealthCheck()

	if needsProbe || forceProbe {
		ctx, cancel := context.WithTimeout(context.Background(), DefaultHealthCheckTimeout)
		defer cancel()
		status = pfs.applyProbeResult(status, pfs.probeSPDYConnection(ctx))
	}
	pfs.applyHealthStatus(status, needsProbe || forceProbe)
}

func (pfs *PortForwardSession) applyProbeResult(status HealthStatus, err error) HealthStatus {
	pfs.healthMu.Lock()
	defer pfs.healthMu.Unlock()
	pfs.lastSPDYProbe = time.Now()
	if err == nil {
		atomic.StoreInt64(&pfs.consecutiveProbeErrors, 0)
		pfs.lastHealthy = time.Now()
		pfs.healthCheckErr = nil
		return HealthStatusHealthy
	}

	consecutiveErrors := atomic.AddInt64(&pfs.consecutiveProbeErrors, 1)
	pfs.healthCheckErr = err
	if consecutiveErrors >= DefaultMaxConsecutiveProbeErrors {
		return HealthStatusUnhealthy
	}
	return HealthStatusDegraded
}

func (pfs *PortForwardSession) applyHealthStatus(status HealthStatus, probed bool) {
	pfs.healthMu.Lock()
	defer pfs.healthMu.Unlock()
	if !probed {
		if status == HealthStatusHealthy {
			pfs.lastHealthy = time.Now()
			pfs.healthCheckErr = nil
		} else if status == HealthStatusDegraded && pfs.lastConnectionError != nil {
			pfs.healthCheckErr = pfs.lastConnectionError
		}
	}
	pfs.healthStatus = status
}

// runHealthCheck runs the periodic hybrid health check in the background.
//
// Started in a separate goroutine from Start().
//
// Hybrid approach:
// - Passive check every 30s (DefaultHealthCheckInterval)
// - SPDY probe every 5 min (DefaultSPDYProbeInterval), idle sessions only
//
// Stops when stopCh is closed.
// Works the same for embedded and remote modes.
func (pfs *PortForwardSession) runHealthCheck() {
	// Ticker for passive checks (30s)
	passiveTicker := time.NewTicker(DefaultHealthCheckInterval)
	defer passiveTicker.Stop()

	// Ticker for SPDY probes (5 min)
	probeTicker := time.NewTicker(DefaultSPDYProbeInterval)
	defer probeTicker.Stop()

	// Save ticker under healthMu so StopHealthCheck's read
	// is race-free. The defer above already stops the ticker on goroutine
	// exit; StopHealthCheck's explicit Stop+nil is defense-in-depth for
	// early Stop() paths that want the ticker fd freed before the
	// goroutine drains its current select branch.
	pfs.healthMu.Lock()
	pfs.healthCheckTicker = passiveTicker
	pfs.healthMu.Unlock()

	// Run the first check right away (after a short delay for initialization)
	initialDelay := time.NewTimer(5 * time.Second)
	defer initialDelay.Stop()

	for {
		select {
		case <-pfs.stopCh:
			// Session stopped - cleanup
			return

		case <-initialDelay.C:
			// Initial health check after 5s delay (passive only)
			pfs.performHealthCheck(false)

		case <-passiveTicker.C:
			// Periodic passive health check
			pfs.performHealthCheck(false)

		case <-probeTicker.C:
			// Skip the active SPDY probe while background work is paused for this
			// cluster — the active probe can re-establish a connection and
			// trigger a background acquire. The loop survives (continue); the
			// passiveTicker branch is unaffected (passive checks are local liveness
			// reads, no exec-plugin launch). nil-safe predicate.
			if pfs.isBackgroundPaused != nil && pfs.isBackgroundPaused(pfs.clusterName) {
				continue
			}
			// Periodic SPDY probe (forced)
			// This ensures that even idle sessions are checked periodically
			pfs.performHealthCheck(true)
		}
	}
}

// StopHealthCheck stops the health check goroutine.
//
// Called from Stop() for graceful shutdown.
func (pfs *PortForwardSession) StopHealthCheck() {
	pfs.healthMu.Lock()
	defer pfs.healthMu.Unlock()

	if pfs.healthCheckTicker != nil {
		pfs.healthCheckTicker.Stop()
		pfs.healthCheckTicker = nil
	}
}

// ConsecutiveProbeErrors returns the current count of consecutive SPDY probe
// failures. Maintained by runHealthCheck() / probeSPDYConnection(). Atomic read.
//
// Used by IsReapEligible and SessionManager.reapOnce.
func (pfs *PortForwardSession) ConsecutiveProbeErrors() int64 {
	return atomic.LoadInt64(&pfs.consecutiveProbeErrors)
}

// IsReapEligible returns true iff the session is idle for longer than idleTTL
// AND probes >= graceProbes.
//
// Semantics:
//   - idleTTL <= 0 is NOT checked here — caller must guard (see reapOnce).
//   - graceProbes <= 0 disables the probe gate (idle-only reap).
//
// Reaper composes "idle AND probe-grace-exhausted" so quiet-but-healthy
// long-lived tunnels (keepalive success, no probe failures) are NOT reaped.
func (pfs *PortForwardSession) IsReapEligible(idleTTL time.Duration, graceProbes int64) bool {
	if time.Since(pfs.LastActivity()) <= idleTTL {
		return false
	}
	if graceProbes <= 0 {
		return true
	}
	return pfs.ConsecutiveProbeErrors() >= graceProbes
}

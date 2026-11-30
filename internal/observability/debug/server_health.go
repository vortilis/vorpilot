// Package debug - server_health.go
//
// Health-check endpoint and component health probes.
//
// /health returns a JSON snapshot whose status field aggregates component
// probes: informer_pool, subscription_manager, kubernetes_api, runtime,
// grpc_server. HTTP status reflects overall health:
// - healthy   → 200 OK
// - degraded  → 206 Partial Content
// - unhealthy → 503 Service Unavailable
//
// Component probes are isolated here so tuning thresholds (e.g. goroutine
// count, memory cap) doesn't churn the handler file.
package debug

import (
	"encoding/json"
	"net/http"
	"runtime"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// HealthStatus is the health state of the system.
type HealthStatus struct {
	Status     string            `json:"status"` // healthy/degraded/unhealthy
	Components map[string]string `json:"components"`
	Timestamp  time.Time         `json:"timestamp"`
}

// handleHealth handles the health check endpoint.
func (ds *DebugServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	health := ds.checkHealth()

	w.Header().Set("Content-Type", "application/json")

	// Set the HTTP status code from the health state
	switch health.Status {
	case "healthy":
		w.WriteHeader(http.StatusOK)
	case "degraded":
		w.WriteHeader(http.StatusPartialContent)
	case "unhealthy":
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		w.WriteHeader(http.StatusInternalServerError)
	}

	if err := json.NewEncoder(w).Encode(health); err != nil {
		ds.logger.TypedWithFields(logpkg.LogTypeHTTP, map[string]any{"error": err.Error()}).Error("Failed to encode health response")
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

// ConfigureReadiness serves /readyz/<name> from check, a non-blocking snapshot
// that answers "READY" (200) or a stable, non-secret reason code (503) —
// independent from /health liveness. An extension adds its processes' checks
// this way. Call before serving: the router is not safe to change
// while it serves. A name configured twice keeps its first check (the router
// matches the first route).
func (ds *DebugServer) ConfigureReadiness(name string, check func() string) {
	if ds == nil || check == nil {
		return
	}
	ds.router.HandleFunc("/readyz/"+name, func(w http.ResponseWriter, _ *http.Request) {
		reason := check()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if reason == "READY" {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_, _ = w.Write([]byte(reason + "\n"))
	}).Methods("GET")
}

// checkHealth checks the health of the system.
func (ds *DebugServer) checkHealth() *HealthStatus {
	components := make(map[string]string)
	var unhealthyCount, degradedCount int

	// Check the InformerPool
	informerStatus := ds.checkInformerPoolHealth()
	components["informer_pool"] = informerStatus
	//nolint:staticcheck // Simple if-else is more readable than switch
	if informerStatus == "unhealthy" {
		unhealthyCount++
	} else if informerStatus == "degraded" {
		degradedCount++
	}

	// Check the SubscriptionManager
	subscriptionStatus := ds.checkSubscriptionManagerHealth()
	components["subscription_manager"] = subscriptionStatus
	//nolint:staticcheck // Simple if-else is more readable than switch
	if subscriptionStatus == "unhealthy" {
		unhealthyCount++
	} else if subscriptionStatus == "degraded" {
		degradedCount++
	}

	// Check Kubernetes connectivity
	k8sStatus := ds.checkKubernetesConnectivity()
	components["kubernetes_api"] = k8sStatus
	//nolint:staticcheck // Simple if-else is more readable than switch
	if k8sStatus == "unhealthy" {
		unhealthyCount++
	} else if k8sStatus == "degraded" {
		degradedCount++
	}

	// Check the runtime state
	runtimeStatus := ds.checkRuntimeHealth()
	components["runtime"] = runtimeStatus
	//nolint:staticcheck // Simple if-else is more readable than switch
	if runtimeStatus == "unhealthy" {
		unhealthyCount++
	} else if runtimeStatus == "degraded" {
		degradedCount++
	}

	// Check the gRPC server (through the metrics collector)
	grpcStatus := ds.checkGRPCServerHealth()
	components["grpc_server"] = grpcStatus
	//nolint:staticcheck // Simple if-else is more readable than switch
	if grpcStatus == "unhealthy" {
		unhealthyCount++
	} else if grpcStatus == "degraded" {
		degradedCount++
	}

	// Determine the overall status
	var overallStatus string
	if unhealthyCount > 0 {
		overallStatus = "unhealthy"
	} else if degradedCount > 0 {
		overallStatus = "degraded"
	} else {
		overallStatus = "healthy"
	}

	return &HealthStatus{
		Status:     overallStatus,
		Components: components,
		Timestamp:  time.Now().UTC(),
	}
}

// checkInformerPoolHealth checks the state of the InformerPool.
func (ds *DebugServer) checkInformerPoolHealth() string {
	if ds.poolRef == nil {
		return "unhealthy"
	}

	// Get informer statistics
	stats := ds.poolRef.GetStats()

	// No active informers but there are subscriptions - that is a problem
	if ds.subManager != nil {
		subscriptions := ds.subManager.GetAllSubscriptions()
		if len(subscriptions) > 0 && stats.ActiveInformers == 0 {
			return "degraded"
		}
	}

	return "healthy"
}

// checkSubscriptionManagerHealth checks the state of the SubscriptionManager.
func (ds *DebugServer) checkSubscriptionManagerHealth() string {
	if ds.subManager == nil {
		return "unhealthy"
	}

	// Check the number of subscriptions
	subscriptions := ds.subManager.GetAllSubscriptions()
	subscriptionCount := len(subscriptions)

	// Check for an unusually large number of subscriptions
	if subscriptionCount > 100 {
		return "degraded"
	}

	return "healthy"
}

// checkKubernetesConnectivity checks that the Kubernetes API is reachable.
func (ds *DebugServer) checkKubernetesConnectivity() string {
	if ds.poolRef == nil {
		return "unhealthy"
	}

	// Check through the metrics collector (for connection errors)
	if ds.metricsCollector != nil {
		metrics := ds.metricsCollector.GetMetrics()

		// No informers although the system is initialized - possible k8s problems
		if informerCount, ok := metrics["informers_count"].(int); ok && informerCount == 0 {
			// This can be normal when there are no subscriptions
			if subscriptionCount, ok := metrics["subscriptions_count"].(int); ok && subscriptionCount > 0 {
				return "degraded"
			}
		}
	}

	return "healthy"
}

// checkRuntimeHealth checks the Go runtime state of the application.
func (ds *DebugServer) checkRuntimeHealth() string {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	goroutineCount := runtime.NumGoroutine()

	// Critical thresholds
	if goroutineCount > 10000 {
		return "unhealthy"
	}

	// Warning thresholds
	if goroutineCount > 1000 {
		return "degraded"
	}

	// Check memory usage (over 1GB)
	if m.Alloc > 1024*1024*1024 {
		return "degraded"
	}

	return "healthy"
}

// checkGRPCServerHealth checks the state of the gRPC server.
func (ds *DebugServer) checkGRPCServerHealth() string {
	// Check through the metrics collector
	if ds.metricsCollector != nil {
		// If the server runs and accepts metrics, gRPC works
		return "healthy"
	}

	return "degraded"
}
